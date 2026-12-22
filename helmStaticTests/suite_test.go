package helmstatictests

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"helmstatictests/engine"
)

// TestSuite is the whole runner. It renders the chart once, then runs two kinds
// of test as subtests:
//
//   - explicit tests from tests.yml: value tests (one chart location against a
//     BaseLineValues entry) and cross tests (two chart locations that must
//     relate)
//   - dynamic tests generated from standards.yaml and guardrails.yaml - one per
//     leaf, asserting every manifest of that kind complies
//
// Nothing about which checks exist lives in Go; it is all in the data files.
// config.yml is configuration only; tests.yml is tests only.
func TestSuite(t *testing.T) {
	// Registered FIRST so its cleanup runs LAST - after every parallel subtest,
	// when t.Failed() is final. summaryLine is filled in by the cleanup that
	// prints the summary.
	var summaryLine string
	recordResult(t, "TestSuite", func() string {
		if summaryLine == "" {
			// A t.Fatalf before the checks ran - a bad data file, an unusable
			// render - so there is no count to report. Say that, rather than
			// printing a blank and looking like a formatting bug.
			return "did not get as far as running checks (see the error above)"
		}
		return summaryLine
	})

	// config.yml first: everything else resolves against it.
	cfg, err := engine.LoadConfig(engine.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		for _, e := range errs {
			t.Errorf("config: %v", e)
		}
		t.Fatalf("config failed validation (%d problems)", len(errs))
	}
	// Set from config before anything that logs; restored so one package's run
	// cannot leak its level into another test binary's.
	defer engine.SetLogLevel(engine.SetLogLevel(cfg.EffectiveLogLevel()))
	if path := cfg.EffectiveLogFile(); path != "" {
		closeLog, err := engine.OpenLogFile(path)
		if err != nil {
			t.Fatalf("%v", err)
		}
		defer func() {
			if err := closeLog(); err != nil {
				t.Errorf("closing log file: %v", err)
			}
		}()
		t.Logf("logging to %s at level %q", path, cfg.EffectiveLogLevel().Label())
	}
	// The audit trail is its own switch, not a log level. Entries are collected
	// per check and written once, sorted, in Cleanup - so the file is contiguous
	// per check and identical between runs despite the parallel subtests.
	auditOn := cfg.EffectiveAudit()
	auditPath := cfg.EffectiveAuditFile()
	defer engine.EnableAudit(engine.EnableAudit(auditOn))
	if auditOn {
		t.Logf("audit trail -> %s", auditPath)
	}

	suitePath := engine.SuitePath()
	suite, err := engine.LoadSuite(suitePath)
	if err != nil {
		t.Fatalf("load suite: %v", err)
	}
	if errs := suite.Validate(); len(errs) > 0 {
		for _, e := range errs {
			t.Errorf("schema: %v", e)
		}
		t.Fatalf("%s failed schema validation (%d problems)", suitePath, len(errs))
	}
	// Resolve wires tests.yml to config.yml: ${pathParams} expanded, manifest
	// aliases pinned to kind+name, baseline.<key> references looked up, named
	// renders merged. A dangling name of any of those fails here, loudly.
	if errs := suite.Resolve(cfg); len(errs) > 0 {
		for _, e := range errs {
			t.Errorf("resolve: %v", e)
		}
		t.Fatalf("tests.yml does not resolve against config.yml (%d problems)", len(errs))
	}

	baseRender := cfg.BaseRenderConfig()
	// HELM_TEST_VALUES / HELM_TEST_VALUES_ONLY still override at run time.
	baseRender.ApplyValuesSources(nil, false)
	if errs := baseRender.ValidateResolved(); len(errs) > 0 {
		for _, e := range errs {
			t.Errorf("render: %v", e)
		}
		t.Fatalf("the render is not fully specified (%d problems)", len(errs))
	}
	kitDir := filepath.Dir(suitePath)
	chartUnderTest := baseRender.ResolvedChartPath(kitDir)
	// An unusable base render stops the run before the policy files are even
	// loaded. Only the fatal case is handled here: every declared values file
	// missing. Individually missing files are skipped and logged by Render.
	if _, err := suite.ValidateValuesFiles(baseRender, kitDir); err != nil {
		t.Fatalf("%v", err)
	}

	// The policy files' {{ .Release.Name }} must be the name helm actually
	// rendered under.
	ctx := engine.TemplateContext(baseRender)
	stdPolicy, err := engine.LoadPolicy(engine.StandardsPath(), "standard", ctx, cfg.KeyValueLists)
	if err != nil {
		t.Fatalf("load standards: %v", err)
	}
	grPolicy, err := engine.LoadPolicy(engine.GuardrailsPath(), "guardrail", ctx, cfg.KeyValueLists)
	if err != nil {
		t.Fatalf("load guardrails: %v", err)
	}
	// Expanded in place, per policy, so each keeps its own source label.
	for _, pol := range []*engine.Policy{stdPolicy, grPolicy} {
		if errs := engine.ExpandKindGroups(pol.Relations, cfg.KindGroups); len(errs) > 0 {
			for _, e := range errs {
				t.Errorf("relations: %v", e)
			}
			t.Fatalf("a policy file references an unknown kind group")
		}
		if errs := engine.ValidateRelations(pol.Relations); len(errs) > 0 {
			for _, e := range errs {
				t.Errorf("relations: %v", e)
			}
			t.Fatalf("a policy file has invalid relations (%d problems)", len(errs))
		}
	}

	// Warnings are collected rather than written to stderr: `go test` buffers a
	// passing package's output away, so a skipped values file would otherwise be
	// invisible unless you ran with -v. They are reprinted in the summary below.
	// Everything else (info/debug) still goes straight out. The render runs
	// before any subtest starts, so swapping the sink here needs no lock.
	var renderWarnings []string
	var defaultSink func(engine.LogLevel, string)
	defaultSink = engine.SetLogSink(func(l engine.LogLevel, msg string) {
		if l == engine.LogWarn {
			renderWarnings = append(renderWarnings, msg)
			return
		}
		defaultSink(l, msg)
	})
	// Tests that name render variants get their own render, cached by input
	// set. Warm() does the base render so a chart that does not render at all
	// fails once, here, rather than inside every subtest.
	renders := engine.NewRenderCache(baseRender, kitDir)
	manifests, err := renders.Warm()
	engine.SetLogSink(defaultSink)
	if err != nil {
		t.Fatalf("render chart: %v", err)
	}
	platform := cfg.EffectivePlatform()

	var (
		mu                      sync.Mutex
		passed, failed, skipped []string
	)
	record := func(res engine.Result) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case res.Skipped:
			skipped = append(skipped, res.Name)
		case res.Passed:
			passed = append(passed, res.Name)
		default:
			failed = append(failed, res.Name)
		}
	}
	report := func(t *testing.T, res engine.Result, desc string) {
		record(res)
		if res.Skipped {
			t.Skip(res.Message)
		}
		if !res.Passed {
			if desc != "" {
				t.Errorf("%s\n  %s", desc, res.Message)
			} else {
				t.Errorf("%s", res.Message)
			}
		}
	}

	// --- explicit tests -----------------------------------------------------
	t.Run("explicit", func(t *testing.T) {
		for _, tc := range suite.Tests {
			tc := tc
			t.Run(tc.Name, func(t *testing.T) {
				t.Parallel()
				if !tc.IsEnabled() || !cfg.Allow(tc.Name) {
					record(engine.Skip(tc.Name, "disabled"))
					t.Skipf("disabled (enabled=%v, config allows=%v)", tc.IsEnabled(), cfg.Allow(tc.Name))
					return
				}
				if tc.Platform != "" && tc.Platform != platform {
					record(engine.Skip(tc.Name, "other platform"))
					t.Skipf("check applies to %s only; running on %s", tc.Platform, platform)
					return
				}
				// Most tests share the base render; one that names render
				// variants gets its own (cached, shared with its peers).
				m := manifests
				if tc.NeedsOwnRender() {
					own, err := renders.For(tc)
					if err != nil {
						report(t, engine.Fail(tc.Name, err.Error()), tc.Description)
						return
					}
					m = own
				}
				report(t, engine.RunTest(tc, m), tc.Description)
			})
		}
	})

	// --- dynamic tests (standards + guardrails) -----------------------------
	runDynamic := func(t *testing.T, source string, entries []engine.Entry) {
		for _, e := range entries {
			e := e
			name := engine.DynamicName(source, e)
			t.Run(engine.DynamicLabel(e), func(t *testing.T) {
				t.Parallel()
				if !cfg.Allow(name) {
					record(engine.Skip(name, "disabled"))
					t.Skip("disabled by config")
					return
				}
				report(t, engine.RunConstraintEntry(source, e, engine.ExtractNone, manifests, cfg), "")
			})
		}
	}
	// One subtest group PER POLICY FILE, carrying both of its mechanisms: the
	// per-manifest constraints and the cross-over relations. So
	// `go test -run TestSuite/guardrail` runs an org unit's entire policy, and
	// the subtest path matches the check name in the audit trail.
	runPolicy := func(t *testing.T, source string, pol *engine.Policy) {
		runDynamic(t, source, pol.Entries)
		for _, r := range pol.Relations {
			r := r
			name := engine.RelationName(r)
			t.Run(r.Name, func(t *testing.T) {
				t.Parallel()
				if !r.IsEnabled() || !cfg.Allow(name) {
					record(engine.Skip(name, "disabled"))
					t.Skip("disabled")
					return
				}
				report(t, engine.RunRelation(r, manifests), r.Describe)
			})
		}
	}
	t.Run("standard", func(t *testing.T) { runPolicy(t, "standard", stdPolicy) })
	t.Run("guardrail", func(t *testing.T) { runPolicy(t, "guardrail", grPolicy) })

	t.Cleanup(func() {
		summaryLine = fmt.Sprintf("%d checks: %d passed, %d failed, %d skipped",
			len(passed)+len(failed)+len(skipped), len(passed), len(failed), len(skipped))
		printSummary(chartUnderTest, baseRender.ReleaseName, platform,
			passed, failed, skipped, renderWarnings)
		if !auditOn {
			return
		}
		// Written after every subtest has finished, so the trail is complete.
		header := []string{
			"suite:    " + suitePath,
			"chart:    " + chartUnderTest,
			"release:  " + baseRender.ReleaseName,
			"platform: " + platform,
			engine.BaseRender().Describe(),
		}
		if err := engine.WriteAuditFile(auditPath, header); err != nil {
			fmt.Printf("  audit: %v\n", err)
			return
		}
		fmt.Printf("  audit trail: %s (%d checks)\n", auditPath, len(engine.AuditEntries()))
	})
}

// printSummary leads with the CHART, deliberately: this kit ships a sample
// chart, so a build that forgets HELM_TEST_CHART (or config.yml's chartPath)
// renders THE SAMPLE and prints a clean, confident, entirely irrelevant
// result. A result you cannot attribute to an input is not a result.
func printSummary(chart, release, platform string, passed, failed, skipped, warnings []string) {
	line := "--------------------------------------------------------------------"
	total := len(passed) + len(failed) + len(skipped)
	fmt.Printf("\n%s\n  chart:    %s\n  release:  %s   platform: %s\n  %d checks: %d passed, %d failed, %d skipped\n",
		line, chart, release, platform, total, len(passed), len(failed), len(skipped))
	// Warnings first: they change what was rendered, so they colour every
	// result below them.
	if len(warnings) > 0 {
		fmt.Printf("\n  WARNINGS (%d):\n", len(warnings))
		for _, w := range warnings {
			fmt.Printf("    ! %s\n", w)
		}
	}
	show := func(label string, names []string, mark string) {
		if len(names) == 0 {
			return
		}
		sort.Strings(names)
		fmt.Printf("\n  %s:\n", label)
		for _, n := range names {
			fmt.Printf("    %s %s\n", mark, n)
		}
	}
	show("PASSED", passed, "+")
	show("FAILED", failed, "-")
	show("SKIPPED", skipped, ".")

	// Every check above ran. What follows this summary is Go's own reporting:
	// "exit status 1" is simply "the binary finished and something failed". A
	// run that really died prints a panic and "exit status 2".
	if len(failed) > 0 {
		fmt.Printf("\n  All %d checks ran to completion. The \"FAIL\" and \"exit status 1\"\n"+
			"  below are Go reporting that %d of them failed - not an abort.\n"+
			"  (A crash would show a panic and \"exit status 2\" instead.)\n",
			total, len(failed))
	}
	fmt.Printf("%s\n", line)
}

// --- which test failed -----------------------------------------------------
//
// Go prints one "FAIL" and "exit status 1" for the whole PACKAGE, immediately
// after TestSuite's summary. This roll-up names the test, so the two lines
// cannot be confused.
var (
	resultMu sync.Mutex
	results  []testResult
)

type testResult struct {
	name   string
	failed bool
	note   string
}

// recordResult registers an outcome for the roll-up. Call it as the FIRST
// statement of a test: cleanups run last-registered-first, so registering first
// means this runs last - after every parallel subtest has finished and
// t.Failed() is final.
func recordResult(t *testing.T, name string, note func() string) {
	t.Cleanup(func() {
		resultMu.Lock()
		defer resultMu.Unlock()
		results = append(results, testResult{name: name, failed: t.Failed(), note: note()})
	})
}

func TestMain(m *testing.M) {
	code := m.Run()
	printRollup(code)
	os.Exit(code)
}

func printRollup(code int) {
	resultMu.Lock()
	defer resultMu.Unlock()
	if len(results) == 0 {
		return
	}
	sort.Slice(results, func(i, j int) bool { return results[i].name < results[j].name })
	fmt.Println("\n====================================================================")
	fmt.Println("  RESULT BY TEST")
	failed := []string{}
	for _, r := range results {
		status := "PASS"
		if r.failed {
			status = "FAIL"
			failed = append(failed, r.name)
		}
		fmt.Printf("    %-16s %s   %s\n", r.name, status, r.note)
	}
	switch {
	case len(failed) == 0:
		fmt.Println("\n  Everything passed.")
	default:
		fmt.Printf("\n  FAILED: %s\n", strings.Join(failed, ", "))
		fmt.Println("  The \"FAIL\" and \"exit status 1\" below refer to THAT test.")
		fmt.Println("  Any test marked PASS above did pass.")
	}
	fmt.Println("====================================================================")
}
