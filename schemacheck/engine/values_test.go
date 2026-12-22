package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// White-box unit tests for values-file resolution. They live with the engine
// because they exercise unexported behaviour (resolveValuesFile) and need no
// chart. The chart-level render tests live in the kit directory instead.

func TestStringListAcceptsScalarAndSequence(t *testing.T) {
	cases := []struct {
		name string
		yml  string
		want []string
	}{
		{"list", "valuesPath: ['./Values', './DevValues']", []string{"./Values", "./DevValues"}},
		{"scalar", "valuesPath: ./Values", []string{"./Values"}},
		{"block list", "valuesPath:\n  - ./a.yaml\n  - ./b.yaml", []string{"./a.yaml", "./b.yaml"}},
		{"absent", "releaseName: my-app", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rc RenderConfig
			if err := yaml.Unmarshal([]byte(tc.yml), &rc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got := []string(rc.ValuesPath); !equalStrings(got, tc.want) {
				t.Errorf("valuesPath = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStringListRejectsMapping(t *testing.T) {
	var rc RenderConfig
	err := yaml.Unmarshal([]byte("valuesPath:\n  a: b\n"), &rc)
	if err == nil {
		t.Fatal("expected an error for a mapping, got nil")
	}
	if !strings.Contains(err.Error(), "expected a path or a list of paths") {
		t.Errorf("error should say what was expected, got: %v", err)
	}
}

// valuesFiles must keep working, and valuesPath must be applied after it so the
// documented "last one wins" holds across both keys.
func TestValuesListOrder(t *testing.T) {
	cases := []struct {
		name string
		rc   RenderConfig
		want []string
	}{
		{"valuesFiles only (unchanged behaviour)",
			RenderConfig{ValuesFiles: StringList{"a", "b"}}, []string{"a", "b"}},
		{"valuesPath only",
			RenderConfig{ValuesPath: StringList{"a", "b"}}, []string{"a", "b"}},
		{"both: valuesFiles first, valuesPath last",
			RenderConfig{ValuesFiles: StringList{"a"}, ValuesPath: StringList{"b"}}, []string{"a", "b"}},
		{"neither", RenderConfig{}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rc.ValuesList(); !equalStrings(got, tc.want) {
				t.Errorf("ValuesList() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveValuesFileExtensionFallback(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("replicaCount: 1\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}
	exact := write("exact.yaml")
	write("Values.yaml")
	write("Legacy.yml")
	// a DIRECTORY named like a bare path must not satisfy the lookup
	if err := os.Mkdir(filepath.Join(dir, "Both"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	both := write("Both.yaml")

	cases := []struct {
		name, in, want string
	}{
		{"exact path as written", "exact.yaml", exact},
		{"bare name finds .yaml", "Values", filepath.Join(dir, "Values.yaml")},
		{"bare name finds .yml", "Legacy", filepath.Join(dir, "Legacy.yml")},
		{"directory is skipped for the .yaml file", "Both", both},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveValuesFile(tc.in, dir, dir)
			if err != nil {
				t.Fatalf("resolveValuesFile(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("resolveValuesFile(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// An exact match must always beat the .yaml fallback, so adding the fallback
// cannot change how an existing suite resolves.
func TestResolveValuesFilePrefersExactMatch(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Values", "Values.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x: 1\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", n, err)
		}
	}
	got, err := resolveValuesFile("Values", dir, dir)
	if err != nil {
		t.Fatalf("resolveValuesFile: %v", err)
	}
	if want := filepath.Join(dir, "Values"); got != want {
		t.Errorf("got %q, want the exact file %q", got, want)
	}
}

// A missing values file is skipped, not fatal: the render goes ahead with the
// ones that are there, in their original order.
func TestResolveValuesSkipsMissingAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"base.yaml", "overlay.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x: 1\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", n, err)
		}
	}
	rc := RenderConfig{ValuesPath: StringList{"base.yaml", "GoneMissing.yaml", "overlay.yaml"}}
	found, missing, err := rc.ResolveValues(dir)
	if err != nil {
		t.Fatalf("a missing file must not be fatal while others exist: %v", err)
	}
	want := []string{filepath.Join(dir, "base.yaml"), filepath.Join(dir, "overlay.yaml")}
	if !equalStrings(found, want) {
		t.Errorf("found = %v, want %v (order preserved, gap closed)", found, want)
	}
	if len(missing) != 1 || !strings.Contains(missing[0], "GoneMissing.yaml") {
		t.Errorf("missing = %v, want one entry naming GoneMissing.yaml", missing)
	}
}

// The one hard stop: files were declared and not one of them is there.
func TestResolveValuesFailsWhenEveryFileIsMissing(t *testing.T) {
	dir := t.TempDir()
	rc := RenderConfig{ValuesPath: StringList{"NoSuchOne", "NoSuchTwo"}}
	found, missing, err := rc.ResolveValues(dir)
	if err == nil {
		t.Fatal("expected an error when no declared values file exists")
	}
	if len(found) != 0 {
		t.Errorf("found = %v, want none", found)
	}
	if len(missing) != 2 {
		t.Errorf("missing = %v, want both entries", missing)
	}
	for _, want := range []string{"NoSuchOne", "NoSuchTwo", "tried:", "none of the 2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
}

// Declaring no values files at all is normal - render the chart defaults.
func TestResolveValuesAllowsNoneDeclared(t *testing.T) {
	found, missing, err := RenderConfig{}.ResolveValues(t.TempDir())
	if err != nil {
		t.Fatalf("declaring no values files must not be an error: %v", err)
	}
	if len(found) != 0 || len(missing) != 0 {
		t.Errorf("found = %v, missing = %v, want both empty", found, missing)
	}
}

// Render must log the skipped file and still produce a manifest set.
func TestValidateRejectsEmptyValuesEntry(t *testing.T) {
	s := &Suite{
		Render: RenderConfig{ReleaseName: "r", ChartPath: "c", ValuesPath: StringList{"ok.yaml", "  "}},
		Tests:  []Test{{Name: "t", Kind: KindCross, Condition: CondEqual}},
	}
	found := false
	for _, e := range s.Validate() {
		if strings.Contains(e.Error(), "values file [1] is empty") {
			found = true
		}
	}
	if !found {
		t.Error("Validate should reject an empty values file entry")
	}
}

// End-to-end against the real chart and a real helm: the LAST values file must
// win. ci/values-ha.yaml sets replicaCount 5, ci/values-region.yaml sets 6.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A "chart:" path must follow the CHART, not the suite - that is what lets a
// build relocate the chart with HELM_TEST_CHART without editing tests.yaml.
func TestResolveValuesFileChartPrefix(t *testing.T) {
	kit := t.TempDir()
	chart := t.TempDir()
	if err := os.MkdirAll(filepath.Join(chart, "ci"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(chart, "ci", "values-ha.yaml")
	if err := os.WriteFile(want, []byte("replicaCount: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveValuesFile("chart:ci/values-ha.yaml", kit, chart)
	if err != nil {
		t.Fatalf("resolveValuesFile: %v", err)
	}
	if got != want {
		t.Errorf("got %q, want %q (resolved against the chart, not the kit)", got, want)
	}
	// A bare relative path does NOT reach the chart - the kit directory is the
	// only place a relative name is looked for. `chart:` is how you ask for the
	// chart's copy.
	if got, err := resolveValuesFile("ci/values-ha.yaml", kit, chart); err == nil {
		t.Errorf("a bare relative path must not resolve under the chart, got %q", got)
	}
	if _, err := resolveValuesFile("chart:", kit, chart); err == nil {
		t.Error("a bare \"chart:\" with no path must be rejected")
	}
}

// HELM_TEST_VALUES names values files at run time. The separator is a colon and
// the "chart:" prefix ENDS in a colon, so the split has to keep them together -
// otherwise "chart:ci/x.yaml" becomes two entries and both are wrong.
func TestSplitValuesEnvKeepsChartPrefix(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"./a.yaml:./b.yaml", []string{"./a.yaml", "./b.yaml"}},
		{"chart:ci/values-ha.yaml", []string{"chart:ci/values-ha.yaml"}},
		{"chart:ci/a.yaml:chart:ci/b.yaml", []string{"chart:ci/a.yaml", "chart:ci/b.yaml"}},
		{"./local.yaml:chart:ci/ha.yaml", []string{"./local.yaml", "chart:ci/ha.yaml"}},
		{"  ./a.yaml : ./b.yaml  ", []string{"./a.yaml", "./b.yaml"}},
		{"./only.yaml", []string{"./only.yaml"}},
	}
	for _, c := range cases {
		got := splitValuesEnv(c.in)
		if !equalStrings(got, c.want) {
			t.Errorf("splitValuesEnv(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// The variable REPLACES the declared list rather than appending, so what it
// names is what renders.
func TestValuesEnvReplacesDeclaredList(t *testing.T) {
	rc := RenderConfig{
		ValuesFiles: StringList{"declared-a.yaml"},
		ValuesPath:  StringList{"declared-b.yaml"},
	}
	t.Setenv(ValuesEnv, "env-1.yaml:env-2.yaml")
	rc.ApplyValuesSources(nil, false)

	if got := rc.ValuesList(); !equalStrings(got, []string{"env-1.yaml", "env-2.yaml"}) {
		t.Errorf("ValuesList() = %v; the env var must replace the declared files, not join them", got)
	}
}

func TestValuesEnvUnsetLeavesDeclaredList(t *testing.T) {
	rc := RenderConfig{ValuesPath: StringList{"declared.yaml"}}
	t.Setenv(ValuesEnv, "")
	rc.ApplyValuesSources(nil, false)
	if got := rc.ValuesList(); !equalStrings(got, []string{"declared.yaml"}) {
		t.Errorf("ValuesList() = %v, want the declared list untouched", got)
	}
}

// config.yaml's valuesFiles replaces what tests.yaml declares, and the env var
// replaces that in turn - one ladder, each level an answer you can point at
// rather than a sum to work out across three files.
func TestValuesSourcePrecedence(t *testing.T) {
	base := func() RenderConfig {
		return RenderConfig{ValuesPath: StringList{"suite.yaml"}}
	}
	t.Run("suite only", func(t *testing.T) {
		t.Setenv(ValuesEnv, "")
		rc := base()
		rc.ApplyValuesSources(nil, false)
		if got := rc.ValuesList(); !equalStrings(got, []string{"suite.yaml"}) {
			t.Errorf("got %v, want the suite's own list", got)
		}
	})
	t.Run("config replaces suite", func(t *testing.T) {
		t.Setenv(ValuesEnv, "")
		rc := base()
		rc.ApplyValuesSources(StringList{"cfg-a.yaml", "cfg-b.yaml"}, false)
		if got := rc.ValuesList(); !equalStrings(got, []string{"cfg-a.yaml", "cfg-b.yaml"}) {
			t.Errorf("got %v, want config.yaml's list", got)
		}
	})
	t.Run("env replaces config", func(t *testing.T) {
		t.Setenv(ValuesEnv, "env.yaml")
		rc := base()
		rc.ApplyValuesSources(StringList{"cfg-a.yaml"}, false)
		if got := rc.ValuesList(); !equalStrings(got, []string{"env.yaml"}) {
			t.Errorf("got %v, want the env var to win", got)
		}
	})
}

// valuesFilesOnly drops the suite-wide `set:` so the files are authoritative -
// but keeps alwaysSet, which selects WHICH object renders.
func TestValuesFilesOnlyFromConfigKeepsAlwaysSet(t *testing.T) {
	t.Setenv(ValuesEnv, "")
	rc := RenderConfig{
		Set:       map[string]string{"replicaCount": "2", "workload.kind": "StatefulSet"},
		AlwaysSet: []string{"workload.kind"},
	}
	rc.ApplyValuesSources(StringList{"a.yaml"}, true)
	if _, ok := rc.Set["replicaCount"]; ok {
		t.Error("valuesFilesOnly must drop values under test from `set`")
	}
	if rc.Set["workload.kind"] != "StatefulSet" {
		t.Error("alwaysSet keys must survive - they select which object renders")
	}
}

// A relative values file is looked for beside the suite file first and then
// UNDER THE CHART ROOT, so `ci/values-ha.yaml` finds the chart's own file
// without spelling out a path from wherever the kit sits.
// A relative name is read from the KIT DIRECTORY ONLY. A search path would mean
// the file actually used depends on which directories happen to hold a matching
// name, so one config could render different values in two environments and
// report confidently in both.
func TestResolveValuesFileDoesNotFallBackToChartRoot(t *testing.T) {
	kit := t.TempDir()
	chart := t.TempDir()
	if err := os.MkdirAll(filepath.Join(chart, "ci"), 0o755); err != nil {
		t.Fatal(err)
	}
	inChart := filepath.Join(chart, "ci", "values-ha.yaml")
	if err := os.WriteFile(inChart, []byte("replicaCount: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// No chart: prefix, not in the kit - this must FAIL rather than silently
	// reaching into the chart.
	_, err := resolveValuesFile("ci/values-ha.yaml", kit, chart)
	if err == nil {
		t.Fatal("a relative name must not resolve under the chart root")
	}
	// ...and because the file DOES exist there, the error says so and names the
	// fix, so this is one edit rather than a hunt.
	for _, want := range []string{"kit directory", "EXISTS under the chart", "chart:ci/values-ha.yaml", inChart} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
	// The explicit form resolves.
	if got, err := resolveValuesFile("chart:ci/values-ha.yaml", kit, chart); err != nil || got != inChart {
		t.Errorf("chart: form: got %q err=%v", got, err)
	}
}

// The kit copy and the chart copy are reached by different spellings, so which
// one a config means is written down rather than inferred from what exists.
func TestResolveValuesFileKitAndChartAreDistinctSpellings(t *testing.T) {
	kit := t.TempDir()
	chart := t.TempDir()
	beside := filepath.Join(kit, "values.yaml")
	inChart := filepath.Join(chart, "values.yaml")
	for _, f := range []string{beside, inChart} {
		if err := os.WriteFile(f, []byte("x: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := resolveValuesFile("values.yaml", kit, chart); got != beside {
		t.Errorf("got %q, want the suite-relative file %q", got, beside)
	}
	if got, _ := resolveValuesFile("chart:values.yaml", kit, chart); got != inChart {
		t.Errorf("chart: prefix must force the chart copy, got %q", got)
	}
}

// A name that is nowhere lists every candidate tried in the kit, so a typo is
// diagnosable. It does NOT mention the chart: the chart was never a candidate,
// and naming it would imply a fallback that does not exist.
func TestResolveValuesFileErrorListsKitCandidates(t *testing.T) {
	kit, chart := t.TempDir(), t.TempDir()
	_, err := resolveValuesFile("nope", kit, chart)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{kit, "nope.yaml", "nope.yml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should list candidate %q, got: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), chart) {
		t.Errorf("the chart was never a candidate; naming it implies a fallback: %v", err)
	}
}

// With NOTHING declared, the chart's own values file is named explicitly rather
// than left to helm. For values.yaml that only improves the audit; for
// values.yml it is a correctness fix - helm's automatic load is values.yaml
// ONLY, so a chart spelling it .yml would otherwise render with no values and
// every check would measure an empty chart.
func TestResolveValuesDefaultsToChartValuesFile(t *testing.T) {
	for _, name := range []string{"values.yaml", "values.yml"} {
		t.Run(name, func(t *testing.T) {
			kit, chart := t.TempDir(), t.TempDir()
			want := filepath.Join(chart, name)
			if err := os.WriteFile(want, []byte("replicaCount: 3\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			rc := RenderConfig{ChartPath: chart}
			found, missing, err := rc.ResolveValues(kit)
			if err != nil {
				t.Fatalf("ResolveValues: %v", err)
			}
			if len(missing) != 0 {
				t.Errorf("missing = %v, want none", missing)
			}
			if len(found) != 1 || found[0] != want {
				t.Errorf("found = %v, want [%s]", found, want)
			}
		})
	}
}

// values.yaml wins when a chart somehow has both - the same file helm itself
// would load, so naming it cannot change behaviour.
func TestResolveValuesPrefersYamlOverYml(t *testing.T) {
	kit, chart := t.TempDir(), t.TempDir()
	yaml := filepath.Join(chart, "values.yaml")
	for _, f := range []string{yaml, filepath.Join(chart, "values.yml")} {
		if err := os.WriteFile(f, []byte("x: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	found, _, err := (RenderConfig{ChartPath: chart}).ResolveValues(kit)
	if err != nil || len(found) != 1 || found[0] != yaml {
		t.Errorf("found = %v err = %v, want [%s]", found, err, yaml)
	}
}

// A chart with no values file at all is legitimate - it renders from template
// defaults - so this adds no -f and is NOT an error.
func TestResolveValuesChartWithoutAValuesFileIsFine(t *testing.T) {
	kit, chart := t.TempDir(), t.TempDir()
	found, missing, err := (RenderConfig{ChartPath: chart}).ResolveValues(kit)
	if err != nil {
		t.Fatalf("a chart with no values file must not be an error: %v", err)
	}
	if len(found) != 0 || len(missing) != 0 {
		t.Errorf("found = %v, missing = %v, want both empty", found, missing)
	}
}
