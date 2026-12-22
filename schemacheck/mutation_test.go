package schemacheck

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"schemacheck/engine"
)

// Mutation testing, as ordinary Go tests.
// =======================================
//
// A green suite proves nothing on its own. A check whose path quietly stopped
// matching, or whose two sides happen to read the same value twice, passes
// forever and catches nothing. The only way to know a check works is to BREAK
// THE CHART and confirm that check goes red.
//
// Each mutation is a subtest, so this behaves like any other Go test:
//
//	go test -run TestMutations                       all of them
//	go test -run 'TestMutations/image_tag' -v        one, verbosely
//	go test -run TestMutations -json                 machine-readable
//	go test -short                                   skips them (they render)
//
// The chart is copied to t.TempDir() and mutated there - THE REAL CHART IS
// NEVER TOUCHED. Evaluation runs IN PROCESS against the package API rather than
// shelling out to `go test`, so there is no recursion, no output scraping, and
// a failure points at the real line.
//
// MUTATE THE CHART, NEVER THE SUITE. Editing tests.yaml to make a check fail
// proves only that you can edit tests.yaml.

// mutation is one break to make, and the checks that must notice.
type mutation struct {
	name     string   // subtest name; keep it -run friendly (no spaces)
	file     string   // template under my-app-chart/templates/
	find     string   // literal text to replace (not a regex)
	replace  string   //
	breaks   string   // what chart fact this destroys
	expected []string // checks that MUST go red. Extra reds are fine.
}

var mutations = []mutation{
	{
		name: "service_health_port", file: "service.yaml",
		find: "port: {{ .Values.service.healthPort }}", replace: "port: 9999",
		breaks:   "Service health port stops matching the collector health_check endpoint",
		expected: []string{"ServiceHealthPortMatchesCollectorHealthPort"},
	},
	{
		name: "replica_count", file: "deployment.yaml",
		find: "replicas: {{ .Values.replicaCount }}", replace: "replicas: 9",
		breaks:   "replica count ignores the values file and leaves the allowed band",
		expected: []string{"WorkloadReplicas", "WorkloadReplicasInRange"},
	},
	{
		name: "service_port_name", file: "service.yaml",
		find:     `- name: {{ .Values.service.appPortName | default "http" }}`,
		replace:  "- name: bogus",
		breaks:   "Service app port renamed, so the Route target no longer names a real port",
		expected: []string{"RouteTargetPortIsAServicePortName", "ServicePortNames"},
	},
	{
		name: "workload_name", file: "deployment.yaml",
		find: "name: {{ .Release.Name }}-deployment", replace: "name: {{ .Release.Name }}-wrongname",
		breaks:   "workload name stops following the release-name convention",
		expected: []string{"WorkloadName"},
	},
	{
		name: "collector_log_level", file: "configmap.yaml",
		find: "level: {{ .Values.collector.logLevel | quote }}", replace: "level: debug",
		breaks:   "collector log level pinned to a too-verbose value",
		expected: []string{"CollectorLogLevelNotTooVerbose"},
	},
	{
		name: "image_tag_unpinned", file: "deployment.yaml",
		find:     "{{ .Values.image.repository }}:{{ .Values.image.tag }}",
		replace:  "{{ .Values.image.repository }}:latest",
		breaks:   "container image tag unpinned to :latest",
		expected: []string{"ContainerImageTagIsPinned", "ContainerImage"},
	},
	// The next two break a NON-Deployment kind, and each names the EXACT kind
	// variant it must turn red. That is the point of expanding a check per kind:
	// breaking the StatefulSet must fail ContainerImageTagIsPinned/StatefulSet
	// and leave /Deployment and /DaemonSet green. A single check covering all
	// three kinds at once could not tell you which object was broken, and a
	// check written against one templated kind would not have looked at these at
	// all.
	{
		name: "statefulset_image_tag", file: "statefulset.yaml",
		find:     "{{ .Values.image.repository }}:{{ .Values.image.tag }}",
		replace:  "{{ .Values.image.repository }}:latest",
		breaks:   "the StatefulSet floats on :latest",
		expected: []string{"ContainerImageTagIsPinned/StatefulSet"},
	},
	{
		name: "daemonset_image_tag", file: "daemonset.yaml",
		find:     "{{ .Values.image.repository }}:{{ .Values.image.tag }}",
		replace:  "{{ .Values.image.repository }}:latest",
		breaks:   "the DaemonSet floats on :latest",
		expected: []string{"ContainerImageTagIsPinned/DaemonSet"},
	},
	{
		name: "run_as_root", file: "deployment.yaml",
		find: "runAsNonRoot: true", replace: "runAsNonRoot: false",
		breaks:   "container allowed to run as root",
		expected: []string{"ContainerRunAsNonRoot"},
	},
}

func TestMutations(t *testing.T) {
	// Three outcomes, counted separately so the summary line can never call a
	// mutation "caught" that was not:
	//
	//   caught  applied, and a check went red that was not already red
	//   missed  applied, and NOTHING went red - that chart fact is unprotected
	//   skipped the checks it relies on are switched off by config, so no
	//           verdict was possible. NOT the same as missed - see the skip
	//           message below.
	var caught, missed, skipped int
	disabled := false
	recordResult(t, "TestMutations", func() string {
		if testing.Short() {
			return "not run (-short)"
		}
		if disabled {
			return "disabled (config) - set mutationTests: true to run"
		}
		total := caught + missed + skipped
		off := fmt.Sprintf("%d not run (their checks are off - see only: in config.yaml)", skipped)
		switch {
		case missed == 0 && skipped == 0:
			return fmt.Sprintf("%d mutations, all caught", total)
		case missed == 0:
			return fmt.Sprintf("%d mutations: %d caught, %s", total, caught, off)
		case skipped == 0:
			return fmt.Sprintf("%d mutations: %d caught, %d NOT CAUGHT", total, caught, missed)
		default:
			return fmt.Sprintf("%d mutations: %d caught, %d NOT CAUGHT, %s", total, caught, missed, off)
		}
	})
	// -short skips mutation testing: it renders the chart once per mutation,
	// which is the slow part of this package.
	if testing.Short() {
		t.Skip("mutation testing renders the chart once per mutation (-short)")
	}
	// Off unless config.yaml says otherwise. Reported in the roll-up as
	// "disabled (config)" rather than passing silently, so a green run is never
	// mistaken for "the checks were validated".
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if !cfg.EffectiveMutationTests() {
		disabled = true
		t.Skip("mutation testing is off: set mutationTests: true in config.yaml, " +
			"or HELM_TEST_MUTATIONS=1 for one run")
	}

	// The 5 deliberate reds fail on the UNMUTATED chart. Without subtracting
	// them every mutation would look like a kill.
	baseline := failingChecks(t)
	t.Logf("baseline: %d checks fail before any mutation: %s",
		len(baseline), strings.Join(baseline, ", "))

	for _, m := range mutations {
		m := m
		t.Run(m.name, func(t *testing.T) {
			// A mutation can only answer "does the suite catch this?" if the
			// checks it depends on are actually RUNNING. With a narrow `only:`
			// in config.yaml - demo mode ships one - they are not, and the run
			// would report NOT CAUGHT: "this chart fact is unprotected". That
			// is false. The fact is protected; the check was switched off. A
			// wrong red is worse than no result, so this SKIPS and says which
			// check is off and how to turn it back on.
			if off := disabledExpectations(t, m); len(off) > 0 {
				mutCount(&skipped)
				t.Skipf("cannot judge this mutation: %s disabled by config.yaml "+
					"(only:/disabled:). Set `only: []` to run mutation testing.",
					strings.Join(off, ", "))
			}
			chart := mutatedChart(t, m)
			// Point the engine at the mutated copy. t.Setenv rather than
			// mutating suite.Render.ChartPath: HELM_TEST_CHART OUTRANKS
			// chartPath, so setting the field would be silently ignored
			// whenever a build sets the variable - and every mutation would
			// then run against the pristine chart and look "not caught".
			t.Setenv("HELM_TEST_CHART", chart)
			newly := setDiff(failingChecks(t), baseline)

			if len(newly) == 0 {
				mutCount(&missed)
				t.Errorf("NOT CAUGHT: %s\n"+
					"  Nothing went red, so this chart fact is unprotected.\n"+
					"  Either add a check for it, or drop this mutation knowingly.", m.breaks)
				return
			}
			mutCount(&caught)
			t.Logf("caught by: %s", strings.Join(newly, ", "))

			for _, want := range m.expected {
				if !containsCheck(newly, declaredKinds(t), want) {
					t.Errorf("%s was expected to catch %q but stayed green.\n"+
						"  Either the check is weaker than it looks, or this expectation is wrong.\n"+
						"  What did catch it: %s", want, m.breaks, strings.Join(newly, ", "))
				}
			}
		})
	}
}

// containsCheck reports whether any red check is `want`, or a per-kind copy of
// it - a kind-dependent check goes red as ContainerImage/StatefulSet, and an
// expectation naming the check should be satisfied by any of its kinds.
func containsCheck(reds, kinds []string, want string) bool {
	for _, r := range reds {
		if r == want || engine.BaseCheckName(r, kinds) == want {
			return true
		}
	}
	return false
}

// mutatedChart copies the chart into t.TempDir(), applies one literal
// replacement, and returns the copy's path. It FAILS if the text was not found:
// a mutation that never happened must never be reported as "not caught".
// mutCount increments a counter. The mutation subtests are deliberately NOT
// parallel - each one renders the chart - so a plain increment is safe.
func mutCount(n *int) { *n++ }

// disabledExpectations lists the checks this mutation relies on that the
// current config would not run.
func disabledExpectations(t *testing.T, m mutation) []string {
	t.Helper()
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	var off []string
	for _, want := range m.expected {
		// An expectation may name the check ("ContainerImage") or one kind's
		// copy ("ContainerImage/StatefulSet"). Allow() handles both.
		if !cfg.Allow(want) {
			off = append(off, want)
		}
	}
	return off
}

// declaredKinds is context.kinds, needed to recognise a "/<Kind>" suffix.
func declaredKinds(t *testing.T) []string {
	t.Helper()
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg.EffectiveContext().KindNames()
}

func mutatedChart(t *testing.T, m mutation) string {
	t.Helper()
	// Whatever chart the run would actually render, including any HELM_TEST_CHART
	// override - not a hardcoded relative path. A build that relocates the chart
	// must still be able to mutation-test it.
	//
	// The chart is declared in config.yaml, not tests.yaml: tests.yaml is
	// assertions only. Reading it from the suite gave an empty path here, which
	// surfaced as "no such file" on the COPY rather than as a missing setting.
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	var rc engine.RenderConfig
	rc.ApplyRunConfig(cfg.ChartPath, cfg.EffectiveContext().ReleaseName, nil, nil)
	if errs := rc.ValidateResolved(); len(errs) > 0 {
		t.Fatalf("%v", errs[0])
	}
	src := rc.ResolvedChartPath(engine.KitDir())
	dst := filepath.Join(t.TempDir(), "chart")
	if err := copyTree(src, dst); err != nil {
		t.Fatalf("copy chart: %v", err)
	}

	target := filepath.Join(dst, "templates", m.file)
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read %s: %v", m.file, err)
	}
	if !strings.Contains(string(raw), m.find) {
		t.Fatalf("mutation %q does not apply - this text is not in %s:\n  %s\n"+
			"The chart changed; fix the mutation before trusting any result from it.",
			m.name, m.file, m.find)
	}
	out := strings.Replace(string(raw), m.find, m.replace, 1)
	if err := os.WriteFile(target, []byte(out), 0o644); err != nil {
		t.Fatalf("write %s: %v", m.file, err)
	}
	return dst
}

// failingChecks evaluates the whole suite - explicit tests plus the dynamic
// standards and guardrails - and returns the sorted names that failed.
// It renders whatever chart the environment currently points at, so a caller
// can select the mutated copy with HELM_TEST_CHART.
//
// This mirrors TestSuite deliberately rather than sharing code with it: if the
// two ever disagree, the mutation results would be measuring something other
// than what the suite reports.
func failingChecks(t *testing.T) []string {
	t.Helper()
	suitePath := engine.SuitePath()
	baseDir := filepath.Dir(suitePath)

	suite, err := engine.LoadSuite(suitePath)
	if err != nil {
		t.Fatalf("load suite: %v", err)
	}
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if errs := cfg.ExpandRunTemplates(); len(errs) > 0 {
		t.Fatalf("config: %v", errs[0])
	}
	suite.Render.ApplyRunConfig(cfg.ChartPath, cfg.EffectiveContext().ReleaseName, cfg.Set, cfg.AlwaysSet)
	if errs := engine.ApplyTestRenders(suite.Tests, cfg.TestRenders, cfg.EffectiveContext().KindNames(), suite.DeclaredNames); len(errs) > 0 {
		t.Fatalf("testRenders: %v", errs[0])
	}
	suite.Render.ApplyValuesSources(cfg.ValuesFiles, cfg.ValuesFilesOnly)
	ctx := engine.TemplateContext(suite.Render)
	stdPolicy, err := engine.LoadPolicy(engine.StandardsPath(), "standard", ctx, cfg.KeyValueLists)
	if err != nil {
		t.Fatalf("load standards: %v", err)
	}
	grPolicy, err := engine.LoadPolicy(engine.GuardrailsPath(), "guardrail", ctx, cfg.KeyValueLists)
	if err != nil {
		t.Fatalf("load guardrails: %v", err)
	}
	standards, guardrails := stdPolicy.Entries, grPolicy.Entries
	var relations []engine.Relation
	for _, pol := range []*engine.Policy{stdPolicy, grPolicy} {
		engine.ExpandKindGroups(pol.Relations, cfg.KindGroups)
		relations = append(relations, pol.Relations...)
	}

	renders := engine.NewRenderCache(suite.Render, baseDir)
	manifests, err := renders.Warm()
	if err != nil {
		t.Fatalf("render chart: %v", err)
	}

	platform := cfg.EffectivePlatform()
	var failed []string
	record := func(r engine.Result) {
		if !r.Passed && !r.Skipped {
			failed = append(failed, r.Name)
		}
	}

	for _, tc := range suite.Tests {
		if !tc.IsEnabled() || !cfg.Allow(tc.Name) {
			continue
		}
		if tc.Platform != "" && tc.Platform != platform {
			continue
		}
		m := manifests
		if tc.NeedsOwnRender() {
			own, err := renders.For(tc)
			if err != nil {
				failed = append(failed, tc.Name)
				continue
			}
			m = own
		}
		record(engine.RunTest(tc, m))
	}
	for _, r := range relations {
		if !r.IsEnabled() || !cfg.Allow(engine.RelationName(r)) {
			continue
		}
		record(engine.RunRelation(r, manifests))
	}
	for _, src := range []struct {
		label   string
		entries []engine.Entry
	}{{"standard", standards}, {"guardrail", guardrails}} {
		for _, e := range src.entries {
			name := engine.DynamicName(src.label, e)
			if !cfg.Allow(name) {
				continue
			}
			record(engine.RunConstraintEntry(src.label, e, engine.ExtractNone, manifests, cfg))
		}
	}

	sort.Strings(failed)
	return failed
}

// --- small helpers ---------------------------------------------------------

func setDiff(all, remove []string) []string {
	drop := make(map[string]bool, len(remove))
	for _, v := range remove {
		drop[v] = true
	}
	var out []string
	for _, v := range all {
		if !drop[v] {
			out = append(out, v)
		}
	}
	return out
}

func contains(hay []string, needle string) bool {
	for _, v := range hay {
		if v == needle {
			return true
		}
	}
	return false
}

// copyTree copies a directory tree of regular files - enough for a Helm chart.
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}
