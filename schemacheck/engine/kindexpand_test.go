package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Per-kind expansion.
// ===================
//
// A chart deploys several kinds at once, and each keeps its paths in a
// different place. These tests pin the behaviour that makes a result
// attributable to ONE kind rather than blurred across all of them.

func writeSuite(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "tests.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func threeKinds() *Context {
	c := &Context{
		ReleaseName: "my-app",
		Kinds: map[string]KindProfile{
			"Deployment":  {PodSpecPath: "$.spec.template.spec", ReplicasPath: "$.spec.replicas"},
			"StatefulSet": {PodSpecPath: "$.spec.template.spec", ReplicasPath: "$.spec.replicas"},
			// No ReplicasPath: a DaemonSet has no such field.
			"DaemonSet": {PodSpecPath: "$.spec.template.spec",
				RenderOverrides: map[string]string{"workload.kind": "DaemonSet"}},
		},
	}
	c.applyDefaults()
	return c
}

const kindDependentSuite = `
render: {releaseName: my-app, chartPath: ../chart}
tests:
  - name: ContainerImage
    kind: value
    condition: Equal
    firstElement: {manifestKind: "{{ .Kind }}", jsonPath: "{{ podSpec }}.containers[*].image"}
    secondElement: {values: ["nginx:1.24.0"]}
`

// A check that references the kind becomes one check per kind, each naming its
// own kind and pointing at its own object.
func TestKindDependentCheckExpandsPerKind(t *testing.T) {
	s, err := LoadSuiteWithContext(writeSuite(t, kindDependentSuite), threeKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(s.Tests) != 3 {
		t.Fatalf("got %d tests, want one per kind", len(s.Tests))
	}
	// Sorted key order, so a run is reproducible.
	want := []string{"ContainerImage/DaemonSet", "ContainerImage/Deployment", "ContainerImage/StatefulSet"}
	for i, w := range want {
		if s.Tests[i].Name != w {
			t.Errorf("test[%d] = %q, want %q", i, s.Tests[i].Name, w)
		}
	}
	for _, tc := range s.Tests {
		kind := tc.Name[strings.LastIndex(tc.Name, "/")+1:]
		if tc.FirstElement.ManifestKind != kind {
			t.Errorf("%s targets %q, want its own kind", tc.Name, tc.FirstElement.ManifestKind)
		}
	}
}

// A kind that declares renderOverrides passes them to its copies, so the kind
// declares once what makes it render instead of every check repeating it.
func TestRenderOverridesTravelWithTheKind(t *testing.T) {
	s, err := LoadSuiteWithContext(writeSuite(t, kindDependentSuite), threeKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, tc := range s.Tests {
		got := tc.Overrides["workload.kind"]
		if strings.HasSuffix(tc.Name, "/DaemonSet") {
			if got != "DaemonSet" {
				t.Errorf("%s: overrides = %v, want the kind's renderOverrides", tc.Name, tc.Overrides)
			}
		} else if got != "" {
			t.Errorf("%s: inherited overrides it did not declare: %v", tc.Name, tc.Overrides)
		}
	}
}

// A check that never mentions the kind must NOT be tripled. Running the same
// assertion three times under three names inflates the count and proves nothing
// extra.
func TestKindIndependentCheckIsKeptOnce(t *testing.T) {
	body := `
render: {releaseName: my-app, chartPath: ../chart}
tests:
  - name: ServiceType
    kind: value
    condition: Equal
    firstElement: {manifestKind: Service, jsonPath: "$.spec.type"}
    secondElement: {values: ["ClusterIP"]}
`
	s, err := LoadSuiteWithContext(writeSuite(t, body), threeKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(s.Tests) != 1 || s.Tests[0].Name != "ServiceType" {
		t.Fatalf("got %d tests %v, want one unsuffixed ServiceType", len(s.Tests), testNames(s.Tests))
	}
	if len(s.Tests[0].Overrides) != 0 {
		t.Errorf("a kind-independent check must not inherit renderOverrides: %v", s.Tests[0].Overrides)
	}
}

// `kinds:` keeps a check out of a kind it cannot hold for - a DaemonSet has no
// replicas - instead of leaving it to fail there.
func TestKindsRestrictionExcludesAKind(t *testing.T) {
	body := `
render: {releaseName: my-app, chartPath: ../chart}
tests:
  - name: ReplicaCount
    kind: value
    kinds: [Deployment, StatefulSet]
    condition: Equal
    firstElement: {manifestKind: "{{ .Kind }}", jsonPath: "{{ replicas }}"}
    secondElement: {values: ["2"]}
`
	s, err := LoadSuiteWithContext(writeSuite(t, body), threeKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got := testNames(s.Tests)
	if strings.Join(got, ",") != "ReplicaCount/Deployment,ReplicaCount/StatefulSet" {
		t.Errorf("tests = %v, want no DaemonSet copy", got)
	}
}

// Naming a check in only:/disabled: must still select every per-kind copy -
// otherwise turning expansion on would silently invalidate every existing
// entry, which would keep matching nothing while looking correct.
func TestConfigPatternMatchesEveryKindCopy(t *testing.T) {
	cfg := &Config{Only: []string{"ContainerImage"}, Context: threeKinds()}
	for _, n := range []string{"ContainerImage/Deployment", "ContainerImage/StatefulSet", "ContainerImage/DaemonSet"} {
		if !cfg.Allow(n) {
			t.Errorf("only: [ContainerImage] should select %s", n)
		}
	}
	if cfg.Allow("ServiceType") {
		t.Error("only: must still exclude an unrelated check")
	}
	// A dynamic check's trailing segment is a path, not a kind, and must not be
	// mistaken for a variant suffix.
	if got := BaseCheckName("standard/Deployment/spec.replicas", cfg.declaredKinds()); got != "standard/Deployment/spec.replicas" {
		t.Errorf("BaseCheckName mangled a dynamic name: %q", got)
	}
}

func TestContextRejectsNoKinds(t *testing.T) {
	c := &Context{ReleaseName: "x"}
	if errs := c.ValidateContext(); len(errs) == 0 {
		t.Error("a context with no kinds must be rejected")
	}
}

func testNames(ts []Test) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Name
	}
	return out
}
