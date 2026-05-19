// Command ktest is the CLI entry point. It loads a Suite from YAML,
// selects matching registered tests, resolves their dependency order,
// and runs them through the configured engine. Exit status: 0 when all
// selected tests pass, 1 otherwise.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/k8s-testing/ktest/pkg/config"
	"github.com/k8s-testing/ktest/pkg/dependency"
	"github.com/k8s-testing/ktest/pkg/framework"
	"github.com/k8s-testing/ktest/pkg/helm"
	"github.com/k8s-testing/ktest/pkg/image"

	// Side-effect imports: each of these registers its tests (and, for
	// terratest, the engine) into the global framework registry.
	// The openshift/types package registers the Route CRD into the
	// helm decoder's scheme.
	_ "github.com/k8s-testing/ktest/pkg/frameworks/terratest"
	_ "github.com/k8s-testing/ktest/pkg/openshift/types"
	_ "github.com/k8s-testing/ktest/pkg/tests/apps/otelcollector/nodeploy"
	_ "github.com/k8s-testing/ktest/pkg/tests/common/nodeploy"
	_ "github.com/k8s-testing/ktest/pkg/tests/common/openshift/nodeploy"
)

func main() {
	var (
		configPath = flag.String("config", "", "path to the suite YAML")
		listOnly   = flag.Bool("list", false, "print the resolved plan and exit without running")
		listTests  = flag.Bool("list-tests", false, "print every registered test ID and exit")
	)
	flag.Parse()

	if *listTests {
		printAllRegisteredTests()
		return
	}
	if *configPath == "" {
		log.Fatal("ktest: -config is required")
	}

	suite, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("ktest: %v", err)
	}

	chartPath, err := resolveChartPath(suite.Helm)
	if err != nil {
		log.Fatalf("ktest: %v", err)
	}

	selected, extraEdges := selectTests(suite)
	if len(selected) == 0 {
		log.Println("ktest: no tests selected; nothing to do")
		return
	}

	if problems := dependency.Validate(selected, extraEdges); len(problems) > 0 {
		for _, p := range problems {
			log.Printf("ktest: %s", p)
		}
		os.Exit(2)
	}

	ordered, err := dependency.Resolve(selected, extraEdges)
	if err != nil {
		log.Fatalf("ktest: %v", err)
	}

	engine, ok := framework.EngineByName(suite.Engine)
	if !ok {
		log.Fatalf("ktest: unknown engine %q (registered: %s)",
			suite.Engine, strings.Join(framework.EngineNames(), ", "))
	}

	if *listOnly {
		printPlan(suite, chartPath, ordered)
		return
	}

	ctx := buildContext(suite, chartPath)
	results := engine.Execute(ctx, ordered)
	exitFromResults(results)
}

func selectTests(suite *config.Suite) ([]framework.Test, []dependency.Edge) {
	// Build a set of selected IDs from no_deploy + deploy entries.
	entries := map[string]config.TestEntry{}
	for _, e := range suite.Tests.NoDeploy {
		if e.IsEnabled() {
			entries[e.ID] = e
		}
	}
	for _, e := range suite.Tests.Deploy {
		if e.IsEnabled() {
			entries[e.ID] = e
		}
	}

	var selected []framework.Test
	for id := range entries {
		t, ok := framework.Lookup(id)
		if !ok {
			log.Printf("ktest: warning: test %q not registered, skipping", id)
			continue
		}
		// Filter by app: app-specific tests only run when the suite
		// is for that app; generic tests always pass.
		if t.App != framework.AppGeneric && t.App != suite.App {
			log.Printf("ktest: skipping %q (declared for app %q, suite is %q)",
				id, t.App, suite.App)
			continue
		}
		// Filter by environment: tests scoped to specific environments
		// (e.g. openshift) are only scheduled when the suite targets
		// one of them.
		if !t.AppliesToEnv(suite.Environment) {
			log.Printf("ktest: skipping %q (environments=%v, suite env is %q)",
				id, t.Environments, suite.Environment)
			continue
		}
		selected = append(selected, t)
	}

	var extra []dependency.Edge
	for _, rule := range suite.ExplicitDependencies {
		for _, req := range rule.Requires {
			extra = append(extra, dependency.Edge{From: rule.Test, To: req})
		}
	}
	return selected, extra
}

// buildContext assembles a Context from the suite. It also flattens the
// app_params subtree so that tests can do `ctx.AppParams[testID]` to
// reach their own params section.
func buildContext(suite *config.Suite, chartPath string) *framework.Context {
	flat := map[string]interface{}{}

	// Top-level "<test_id>: {key: value}" sections in app_params[app]
	// are copied verbatim. Test functions read their own subtree by
	// looking up params[testID] and then drilling into it; the helper
	// param funcs (boolParam etc.) handle missing maps gracefully.
	if perApp, ok := suite.AppParams[suite.App]; ok {
		for testID, params := range perApp {
			flat[testID] = params
		}
	}

	// Also copy any per-test "params:" from the test selection so
	// per-suite overrides don't require restructuring the YAML.
	for _, e := range suite.Tests.NoDeploy {
		if len(e.Params) > 0 {
			flat[e.ID] = e.Params
		}
	}
	for _, e := range suite.Tests.Deploy {
		if len(e.Params) > 0 {
			flat[e.ID] = e.Params
		}
	}

	// Surface params at top level too (so tests can do
	// `ctx.AppParams[key]` directly if they prefer).
	ctxParams := map[string]interface{}{}
	for k, v := range flat {
		ctxParams[k] = v
		if m, ok := v.(map[string]interface{}); ok {
			for kk, vv := range m {
				ctxParams[kk] = vv
			}
		}
	}

	return &framework.Context{
		AppName:        suite.App,
		ChartPath:      chartPath,
		ReleaseName:    suite.Helm.ReleaseName,
		Namespace:      suite.Helm.Namespace,
		ValuesFiles:    suite.Helm.ValuesFiles,
		SetValues:      suite.Helm.SetValues,
		AppParams:      ctxParams,
		Logger:         &stdLogger{},
		HelmRenderer:   &helm.Renderer{},
		ImageInspector: &image.CraneInspector{},
	}
}

func resolveChartPath(h config.HelmConfig) (string, error) {
	var repo *helm.RepoSpec
	if h.ChartRepo != nil {
		repo = &helm.RepoSpec{
			URL:     h.ChartRepo.URL,
			Name:    h.ChartRepo.Name,
			Chart:   h.ChartRepo.Chart,
			Version: h.ChartRepo.Version,
		}
	}
	return helm.ChartPathFor(h.ChartPath, repo, "")
}

func printAllRegisteredTests() {
	fmt.Println("Registered tests:")
	for _, t := range framework.All() {
		env := "any"
		if len(t.Environments) > 0 {
			env = fmt.Sprintf("%v", t.Environments)
		}
		fmt.Printf("  %s\t[%s]\tapp=%s\tenv=%s\n", t.ID, t.Category, t.App, env)
		fmt.Printf("    %s\n", t.Description)
	}
}

func printPlan(suite *config.Suite, chartPath string, ordered []framework.Test) {
	fmt.Printf("Suite: %s (app=%s, env=%s, engine=%s)\n",
		suite.SuiteName, suite.App, suite.Environment, suite.Engine)
	fmt.Printf("Chart: %s\n", chartPath)
	fmt.Println("Plan:")
	for i, t := range ordered {
		fmt.Printf("  %d. %s [%s]\n", i+1, t.ID, t.Category)
	}
}

func exitFromResults(results []framework.Result) {
	pass, fail := 0, 0
	for _, r := range results {
		if r.Passed {
			pass++
			fmt.Printf("PASS  %s\n", r.TestID)
		} else if r.Skipped {
			fmt.Printf("SKIP  %s: %s\n", r.TestID, r.Reason)
		} else {
			fail++
			fmt.Printf("FAIL  %s\n  %s\n", r.TestID, r.Reason)
		}
	}
	fmt.Printf("\n%d passed, %d failed, %d total\n", pass, fail, len(results))
	if fail > 0 {
		os.Exit(1)
	}
}

// stdLogger routes framework logs through the standard library logger.
type stdLogger struct{}

func (stdLogger) Logf(f string, a ...interface{})    { log.Printf(f, a...) }
func (stdLogger) Errorf(f string, a ...interface{})  { log.Printf("ERROR: "+f, a...) }
