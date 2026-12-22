package engine

import (
	"strings"
	"testing"
)

// Pinning a check to ONE kind.
// ============================
//
// Sometimes a check is about one specific workload rather than "whichever
// workloads this chart has" - a collector config only one Deployment consumes,
// say. There are two ways to write that and they are NOT equivalent. These
// tests pin the difference, because the wrong one fails in a way that looks
// like a chart defect.
//
// Use `kinds: [Deployment]`. See below for what the other way does.

func pinKinds() *Context {
	c := &Context{ReleaseName: "my-app", Kinds: map[string]KindProfile{
		"Deployment": {PodSpecPath: "$.spec.template.spec"},
		"DaemonSet":  {PodSpecPath: "$.spec.template.spec"},
		// A kind that keeps its pod spec somewhere else entirely. This is what
		// makes the difference visible: with every kind sharing one podSpecPath
		// the two approaches happen to agree, which is why the bad one survives
		// review until someone adds a CronJob.
		"CronJob": {PodSpecPath: "$.spec.jobTemplate.spec.template.spec"},
	}}
	c.applyDefaults()
	return c
}

// THE TRAP. Hardcoding manifestKind while leaving {{ podSpec }} templated does
// NOT pin the check. It still references the kind - through podSpec - so it is
// still expanded once per kind, and every copy points at the Deployment with a
// DIFFERENT kind's path. The CronJob copy asks for $.spec.jobTemplate... on a
// Deployment, which matches nothing, and a path that matches nothing FAILS.
// The report reads as a chart defect; the chart is fine.
func TestLiteralManifestKindDoesNotPinTheCheck(t *testing.T) {
	body := `
render: {releaseName: my-app, chartPath: ../chart}
tests:
  - name: CollectorPort
    kind: cross
    condition: Subset
    firstElement: {manifestKind: ConfigMap, jsonPath: "$.data"}
    secondElement: {manifestKind: Deployment, jsonPath: "{{ podSpec }}.containers[*].ports[*].containerPort"}
`
	s, err := LoadSuiteWithContext(writeSuite(t, body), pinKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(s.Tests) == 1 {
		t.Fatalf("expected this NOT to pin the check, but it produced one test: %v", testNames(s.Tests))
	}
	var mismatched int
	for _, tc := range s.Tests {
		if tc.SecondElement.ManifestKind == "Deployment" &&
			strings.Contains(tc.SecondElement.JSONPath, "jobTemplate") {
			mismatched++
		}
	}
	if mismatched == 0 {
		t.Error("expected a copy pairing Deployment with another kind's pod path")
	}
	t.Logf("%d copies, %d pairing Deployment with a foreign path - this is the trap",
		len(s.Tests), mismatched)
}

// THE FIX. `kinds:` restricts which kinds the check is expanded for, so exactly
// one copy exists, it carries THAT kind's paths, and it keeps its plain name -
// there is nothing to disambiguate when only one kind applies.
func TestKindsRestrictionPinsTheCheck(t *testing.T) {
	body := `
render: {releaseName: my-app, chartPath: ../chart}
tests:
  - name: CollectorPort
    kind: cross
    kinds: [Deployment]
    condition: Subset
    firstElement: {manifestKind: ConfigMap, jsonPath: "$.data"}
    secondElement: {manifestKind: "{{ .Kind }}", jsonPath: "{{ podSpec }}.containers[*].ports[*].containerPort"}
`
	s, err := LoadSuiteWithContext(writeSuite(t, body), pinKinds())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(s.Tests) != 1 {
		t.Fatalf("got %v, want exactly one check", testNames(s.Tests))
	}
	got := s.Tests[0]
	if got.Name != "CollectorPort" {
		t.Errorf("name = %q, want no kind suffix when only one kind applies", got.Name)
	}
	if got.SecondElement.ManifestKind != "Deployment" {
		t.Errorf("targets %q, want Deployment", got.SecondElement.ManifestKind)
	}
	if strings.Contains(got.SecondElement.JSONPath, "jobTemplate") {
		t.Errorf("path %q came from the wrong kind", got.SecondElement.JSONPath)
	}
}
