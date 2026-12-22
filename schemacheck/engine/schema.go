// Package schemacheck validates a rendered Helm chart against requirements that
// live entirely in data files - no Go code changes to add, change, or remove a
// check. There are two ways to state a requirement:
//
//   - tests.yaml: explicit, named tests. A "cross" test compares two locations
//     in the rendered chart; a "value" test compares one location against a
//     value looked up in config.yaml's defaults: block.
//
//   - standards.yaml / guardrails.yaml: manifest-shaped constraint files. Every
//     leaf becomes a DYNAMIC test that checks that EVERY manifest of that kind
//     complies. standards and guardrails are identical in mechanism; keep hard
//     security/safety limits in guardrails and softer conventions in standards.
//
// The three data files - defaults, standards, guardrails - all share the same
// nested, manifest-shaped format (see constraints.go).
package engine

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Kind is what an explicit test compares.
type Kind string

const (
	KindCross Kind = "cross" // first element vs second element, both in the chart
	KindValue Kind = "value" // first element vs a value from config.yaml defaults:
)

// Condition is how two value sets must relate. The quantity conditions
// (LessThan ...) parse both sides as Kubernetes quantities (250m, 64Mi).
type Condition string

const (
	CondEqual          Condition = "Equal"
	CondNotEqual       Condition = "NotEqual"
	CondSubset         Condition = "Subset"   // every first value is in second (a.k.a. one-of)
	CondSuperset       Condition = "Superset" // every second value is in first
	CondNoneOf         Condition = "NoneOf"
	CondRegEX          Condition = "RegEX"
	CondRange          Condition = "Range" // numeric, second = [min, max]
	CondExists         Condition = "Exists"
	CondAbsent         Condition = "Absent"
	CondLessThan       Condition = "LessThan"
	CondLessOrEqual    Condition = "LessOrEqual"
	CondGreaterThan    Condition = "GreaterThan"
	CondGreaterOrEqual Condition = "GreaterOrEqual"

	// Added for the helmTests port. Each has no expressible equivalent above:
	// EachUnder is path containment, NoneHasSuffix cannot be written as a RE2
	// regex (no negative lookahead), QuantityAtMost is PAIRWISE rather than
	// all-against-one, and Unique asserts a property of the first set alone.
	CondEachUnder      Condition = "EachUnder"      // every first value lives under some second value (path prefix)
	CondNoneHasSuffix  Condition = "NoneHasSuffix"  // no first value ends with any second value
	CondQuantityAtMost Condition = "QuantityAtMost" // pairwise first[i] <= second[i], quantity-aware
	CondQuantityRange  Condition = "QuantityRange"  // every first value within [second[0], second[1]] as quantities
	CondUnique         Condition = "Unique"         // no duplicates in the first set
)

var knownConditions = map[Condition]bool{
	CondEqual: true, CondNotEqual: true, CondSubset: true, CondSuperset: true,
	CondNoneOf: true, CondRegEX: true, CondRange: true, CondExists: true, CondAbsent: true,
	CondLessThan: true, CondLessOrEqual: true, CondGreaterThan: true, CondGreaterOrEqual: true,
	CondEachUnder: true, CondNoneHasSuffix: true, CondQuantityAtMost: true,
	CondQuantityRange: true, CondUnique: true,
}

// Extract is an optional transform applied to each resolved value before it is
// compared, so a check can line up values stored in different shapes.
type Extract string

const (
	ExtractNone             Extract = ""
	ExtractPortFromEndpoint Extract = "portFromEndpoint" // "0.0.0.0:8080" -> "8080"
	ExtractImageTag         Extract = "imageTag"         // "nginx:1.24.0"  -> "1.24.0"
	ExtractDirname          Extract = "dirname"          // "/a/b/c.json"   -> "/a/b"
)

var knownExtracts = map[Extract]bool{
	ExtractNone: true, ExtractPortFromEndpoint: true, ExtractImageTag: true, ExtractDirname: true,
}

// Element is one side of an explicit test.
//
// For a chart element (any first element, and the second element of a cross
// check) ManifestKind + Filter + JSONPath locate a set of values in the
// rendered manifests. Filter picks which resources of that kind participate, so
// a chart that deploys several resources of the same kind (two Deployments, two
// Services, several RoleBindings) can be disambiguated.
//
// For the second element of a VALUE check the expectation is written inline in
// Values; nothing is looked up elsewhere.
type Element struct {
	// ManifestKind names the kind this element reads. A check that must cover
	// SEVERAL kinds does not list them here - it references {{ .Kind }} and is
	// expanded once per entry in context.kinds, which gives each kind its own
	// paths and its own verdict. See LoadSuiteWithContext.
	ManifestKind string `yaml:"manifestKind,omitempty"`

	Filter   string  `yaml:"filter,omitempty"` // "all" (default) | "name=<x>" | "<jsonPath>=<value>"
	JSONPath string  `yaml:"jsonPath,omitempty"`
	Extract  Extract `yaml:"extract,omitempty"`

	// Values is the expected set for the second element of a value check,
	// written inline:
	//
	//   secondElement: { values: ["ClusterIP"] }
	//
	// This is the ONLY way to state an expectation. A shared store keyed by
	// (kind, jsonPath) existed until 2026-07-31 and had no users: every check
	// carries its own expectation, which reads better next to the path it
	// applies to than in a separate block you have to cross-reference.
	Values StringList `yaml:"values,omitempty"`
}

// Test is a single named assertion in tests.yaml.
type Test struct {
	Name          string    `yaml:"name"`
	Kind          Kind      `yaml:"kind"`
	Enabled       *bool     `yaml:"enabled,omitempty"` // default true when absent
	Description   string    `yaml:"description,omitempty"`
	Condition     Condition `yaml:"condition"`
	FirstElement  Element   `yaml:"firstElement"`
	SecondElement Element   `yaml:"secondElement"`

	// Per-test render controls. A test that sets Overrides, ValuesPath or
	// ValuesFilesOnly needs its OWN render of the chart; the runner renders it
	// once and caches it, so N tests sharing a render share the helm call.
	// Kinds restricts a kind-dependent check to some of the kinds declared in
	// context.kinds. Absent means every declared kind.
	//
	// This is how a check that cannot hold for a kind is kept out of that kind's
	// expansion rather than left to fail: a DaemonSet has no replicas field, so
	// a replica check listing [Deployment, StatefulSet] is stating a fact about
	// Kubernetes, not hiding a failure. Excluding a kind whose check WOULD have
	// held is the misuse to watch for - it is indistinguishable from coverage.
	Kinds StringList `yaml:"kinds,omitempty"`

	Platform string `yaml:"platform,omitempty"` // "openshift" | "kubernetes"; skipped on the other

	// Render settings are NOT read from tests.yaml - `yaml:"-"`. A test file
	// says WHAT to assert; how the chart renders is config.yaml's job, under
	// testRenders:. These fields are filled in by ApplyTestRenders.
	Overrides       map[string]string `yaml:"-"`
	ValuesPath      StringList        `yaml:"-"`
	ValuesFilesOnly *bool             `yaml:"-"`
	AllowMissing    *bool             `yaml:"allowMissing,omitempty"` // a path matching nothing skips instead of failing
}

// IsValuesFilesOnly reports whether the suite-wide `set` is dropped for this test.
func (t Test) IsValuesFilesOnly() bool { return t.ValuesFilesOnly != nil && *t.ValuesFilesOnly }

// AllowsMissing reports whether an unmatched path skips rather than fails.
func (t Test) AllowsMissing() bool { return t.AllowMissing != nil && *t.AllowMissing }

// NeedsOwnRender reports whether this test cannot use the suite's base render.
func (t Test) NeedsOwnRender() bool {
	return len(t.Overrides) > 0 || len(t.ValuesPath) > 0 || t.IsValuesFilesOnly()
}

// IsEnabled reports the effective enabled state (default true when absent).
func (t Test) IsEnabled() bool { return t.Enabled == nil || *t.Enabled }

// RenderConfig tells the runner how to render the chart under test.
//
// valuesFiles and valuesPath both declare values files and both accept either a
// single path or a list. They are one ordered knob - see values.go for the
// precedence and path-resolution rules. The short version: last file wins, and
// `set` beats them all.
type RenderConfig struct {
	ReleaseName string            `yaml:"releaseName"`
	ChartPath   string            `yaml:"chartPath"`             // relative to the suite file
	ValuesFiles StringList        `yaml:"valuesFiles,omitempty"` // relative to the suite file
	ValuesPath  StringList        `yaml:"valuesPath,omitempty"`  // same, applied after valuesFiles
	Set         map[string]string `yaml:"set,omitempty"`         // --set overrides

	// AlwaysSet names `set` keys that survive a test's valuesFilesOnly.
	// valuesFilesOnly exists so a test can judge a real values file without the
	// suite's --set outranking it - but a key that SELECTS WHAT RENDERS (which
	// workload kind, say) is harness wiring, not a value under test. Dropping it
	// would render a different object and the test would look for something that
	// is not there. Declared here rather than hardcoded so it stays chart-specific
	// data, not Go.
	AlwaysSet []string `yaml:"alwaysSet,omitempty"`
}

// Suite is the whole tests.yaml file.
type Suite struct {
	// DeclaredNames is every check name tests.yaml declares, BEFORE `kinds:`
	// filtering removes any and before per-kind expansion renames them. It is
	// what config.yaml's testRenders keys are validated against: a key naming a
	// check that was merely filtered out of THIS run is fine, a key naming a
	// check that does not exist is a typo.
	DeclaredNames []string `yaml:"-"`

	// Render is NOT read from tests.yaml - `yaml:"-"`. Everything about how the
	// chart renders (chart, release, values files, set) is declared in
	// config.yaml, so there is one place to look and nothing to keep in step.
	Render RenderConfig `yaml:"-"`
	Tests  []Test       `yaml:"tests"`
}

// LoadSuite reads a tests file, expands it as a Go template against
// context.yaml, then parses it as YAML (JSON is valid YAML, so both work).
//
// The template step is what makes the checks workload-generic: a check writes
// {{ .Kind }} and {{ podSpec }} instead of "Deployment" and
// "$.spec.template.spec". A suite with no template expressions is unaffected -
// expanding it is a no-op.
func LoadSuite(path string) (*Suite, error) {
	// The template context lives in config.yaml's `context:` block, so loading a
	// suite means reading the config too. Cheap, and it keeps every caller -
	// the runner, cmd/validate, the mutation tests - on one source of truth.
	cfg, err := LoadConfig(ConfigPath())
	if err != nil {
		return nil, err
	}
	return LoadSuiteWithContext(path, cfg.EffectiveContext())
}

// LoadSuiteWithContext is LoadSuite against a context supplied by the caller.
func LoadSuiteWithContext(path string, ctx *Context) (*Suite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading suite %s: %w", path, err)
	}
	if errs := ctx.ValidateContext(); len(errs) > 0 {
		return nil, errs[0]
	}
	kinds := ctx.KindNames()

	// The render block is expanded against the first kind. It must not depend on
	// which kind that is - a kind that needs its own render says so in its
	// renderOverrides, which is merged into the tests expanded for it.
	base, err := expandSuite(path, raw, ctx.forKind(kinds[0]))
	if err != nil {
		return nil, err
	}
	base.DeclaredNames = declaredNames(base.Tests)
	if len(kinds) == 1 {
		// One kind: nothing to disambiguate, so no name suffix - the names stay
		// exactly as tests.yaml wrote them. Its renderOverrides still apply,
		// and to EVERY test: with a single kind they all want the same render,
		// and the cache collapses them onto one helm call. Skipping the merge
		// here is what made HELM_TEST_KIND=StatefulSet check a StatefulSet
		// against a render that only contained a Deployment.
		ov := ctx.Kinds[kinds[0]].RenderOverrides
		kept := base.Tests[:0]
		for _, t := range base.Tests {
			// `kinds:` applies here too. A replica check listing
			// [Deployment, StatefulSet] must not run at all on a DaemonSet-only
			// run - it would look for $.spec.replicas on an object that has no
			// such field and report a failure that is really a category error.
			if len(t.Kinds) > 0 && !containsFold(t.Kinds, kinds[0]) {
				continue
			}
			t.Overrides = mergeOverrides(ov, t.Overrides)
			kept = append(kept, t)
		}
		base.Tests = kept
		return base, nil
	}

	// Expand the WHOLE file once per profile. Every expansion comes from the
	// same source, so tests line up by index - which is why the count is checked
	// rather than assumed. Matching by name would break on a check whose NAME
	// interpolates the kind.
	perKind := make([][]Test, len(kinds))
	perKind[0] = base.Tests
	for i := 1; i < len(kinds); i++ {
		s, err := expandSuite(path, raw, ctx.forKind(kinds[i]))
		if err != nil {
			return nil, fmt.Errorf("kind %s: %w", kinds[i], err)
		}
		if len(s.Tests) != len(base.Tests) {
			return nil, fmt.Errorf(
				"suite %s expands to %d tests for %s but %d for %s - a template conditional on the kind changed the test COUNT, which this cannot line up",
				path, len(s.Tests), kinds[i], len(base.Tests), kinds[0])
		}
		perKind[i] = s.Tests
	}

	out := &Suite{Render: base.Render, DeclaredNames: base.DeclaredNames}
	for i := range base.Tests {
		variants, used, err := applicableVariants(perKind, kinds, i)
		if err != nil {
			return nil, err
		}
		if len(variants) == 0 {
			continue // `kinds:` on the test excluded every declared kind
		}
		// A test that expands IDENTICALLY for every kind does not reference the
		// kind at all - a Service or Route check. Emitting it once per kind
		// would run the same assertion N times under N names, inflating the
		// count while saying nothing new. It is kept once, unsuffixed, and does
		// NOT inherit renderOverrides: it has no reason to force extra renders.
		if identicalTests(variants) {
			out.Tests = append(out.Tests, variants[0])
			continue
		}
		for j, v := range variants {
			v.Name = KindVariantName(v.Name, used[j])
			v.Overrides = mergeOverrides(ctx.Kinds[used[j]].RenderOverrides, v.Overrides)
			out.Tests = append(out.Tests, v)
		}
	}
	return out, nil
}

// expandSuite renders the file as a template against one context and parses it.
func expandSuite(path string, raw []byte, ctx *Context) (*Suite, error) {
	expanded, err := ctx.renderTemplate(suiteName(path), raw)
	if err != nil {
		return nil, fmt.Errorf("suite %s: %w", path, err)
	}
	var s Suite
	if err := yaml.Unmarshal(expanded, &s); err != nil {
		return nil, fmt.Errorf("parsing suite %s: %w", path, err)
	}
	return &s, nil
}

// applicableVariants collects the expansion of test i for every kind the test
// applies to, honouring its `kinds:` restriction.
func applicableVariants(perKind [][]Test, kinds []string, i int) ([]Test, []string, error) {
	var variants []Test
	var used []string
	want := perKind[0][i].Kinds
	for j, k := range kinds {
		t := perKind[j][i]
		// `kinds:` must be a literal list, not something the template varies by
		// kind - otherwise "which kinds does this test apply to" would depend on
		// which kind you asked, which is circular.
		if j > 0 && !sameStrings(t.Kinds, want) {
			return nil, nil, fmt.Errorf(
				"test %q: kinds: differs between the %s and %s expansions - it must be a literal list, not templated on the kind",
				perKind[0][i].Name, kinds[0], k)
		}
		if len(want) > 0 && !containsFold(want, k) {
			continue
		}
		variants = append(variants, t)
		used = append(used, k)
	}
	return variants, used, nil
}

// KindVariantName names one kind's copy of a kind-dependent check:
// "ContainerImage" + "StatefulSet" -> "ContainerImage/StatefulSet".
//
// The kind is the last path segment, matching how the dynamic checks already
// name themselves (standard/Deployment/spec.replicas). It nests under the check
// name for `go test -run`, so -run 'TestSuite/explicit/ContainerImage' selects
// every kind's copy.
func KindVariantName(base, kind string) string { return base + "/" + kind }

// BaseCheckName strips a trailing "/<Kind>" variant marker, so naming a check in
// only:/disabled: selects all of its per-kind copies. `kinds` is the declared
// set, which is what keeps this from mistaking a dynamic check's trailing path
// segment for a kind.
func BaseCheckName(name string, kinds []string) string {
	for _, k := range kinds {
		if suffix := "/" + k; strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

// identicalTests reports whether every variant expanded to the same test, which
// means the test never referenced the workload.
func identicalTests(ts []Test) bool {
	first, err := yaml.Marshal(ts[0])
	if err != nil {
		return false
	}
	for _, t := range ts[1:] {
		b, err := yaml.Marshal(t)
		if err != nil || !bytes.Equal(first, b) {
			return false
		}
	}
	return true
}

// mergeOverrides layers a test's own overrides on top of its profile's, so a
// test can still override what the profile set.
func mergeOverrides(profile, test map[string]string) map[string]string {
	if len(profile) == 0 {
		return test
	}
	out := make(map[string]string, len(profile)+len(test))
	for k, v := range profile {
		out[k] = v
	}
	for k, v := range test {
		out[k] = v
	}
	return out
}

func sameStrings(a, b StringList) bool {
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

func containsFold(list StringList, want string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

// Validate checks the suite against the schema and returns every problem found.
func (s *Suite) Validate() []error {
	var errs []error
	add := func(format string, a ...interface{}) { errs = append(errs, fmt.Errorf(format, a...)) }

	// releaseName and chartPath are NOT checked here. Either may come from
	// config.yaml instead of tests.yaml, and this runs before config is loaded.
	// They are required on the RESOLVED render - see RenderConfig.ValidateResolved.
	for i, v := range s.Render.ValuesList() {
		if strings.TrimSpace(v) == "" {
			add("render values file [%d] is empty", i)
		}
	}
	if len(s.Tests) == 0 {
		add("no tests defined")
	}

	seen := map[string]bool{}
	for i, t := range s.Tests {
		where := t.Name
		if where == "" {
			where = fmt.Sprintf("tests[%d]", i)
			add("%s: name is required", where)
		}
		if seen[t.Name] && t.Name != "" {
			add("%s: duplicate test name", where)
		}
		seen[t.Name] = true

		switch t.Kind {
		case KindCross, KindValue:
		default:
			add("%s: kind must be %q or %q, got %q", where, KindCross, KindValue, t.Kind)
		}

		if !knownConditions[t.Condition] {
			add("%s: unknown condition %q (valid: %s)", where, t.Condition, conditionList())
		}

		validateChartElement(where+".firstElement", t.FirstElement, add)

		// Exists, Absent and Unique are properties of the first set alone, so
		// they carry no expected value and need no second element.
		needsSecond := t.Condition != CondExists && t.Condition != CondAbsent && t.Condition != CondUnique
		switch t.Kind {
		case KindValue:
			if len(t.SecondElement.Values) == 0 && needsSecond {
				add("%s.secondElement: a value check needs an expectation - values: [...]", where)
			}
			validateExtract(where+".secondElement", t.SecondElement.Extract, add)
		case KindCross:
			if needsSecond {
				validateChartElement(where+".secondElement", t.SecondElement, add)
			}
		}
	}
	return errs
}

// ValidateValuesFiles checks the declared values files against the filesystem
// before anything renders. It is kept out of Validate because it needs the
// directory of the suite file and touches the disk, while Validate is pure
// schema.
//
// missing lists the files that are not there - a warning, not a failure. err is
// returned only when files were declared and none of them exist, which must
// stop the run.
func (s *Suite) ValidateValuesFiles(baseDir string) (missing []string, err error) {
	_, missing, err = s.Render.ResolveValues(baseDir)
	return missing, err
}

func validateChartElement(where string, e Element, add func(string, ...interface{})) {
	if strings.TrimSpace(e.ManifestKind) == "" {
		add("%s: manifestKind is required", where)
	}
	if strings.TrimSpace(e.JSONPath) == "" {
		add("%s: jsonPath is required", where)
	} else if !strings.HasPrefix(strings.TrimSpace(e.JSONPath), "$") {
		add("%s: jsonPath must start with $ (got %q)", where, e.JSONPath)
	}
	validateFilter(where, e.Filter, add)
	validateExtract(where, e.Extract, add)
}

func validateFilter(where, filter string, add func(string, ...interface{})) {
	f := strings.TrimSpace(filter)
	if f == "" || f == "all" {
		return
	}
	if !strings.Contains(f, "=") {
		add("%s: filter must be \"all\", \"name=<value>\", or \"<jsonPath>=<value>\" (got %q)", where, filter)
	}
}

func validateExtract(where string, e Extract, add func(string, ...interface{})) {
	if !knownExtracts[e] {
		add("%s: unknown extract %q", where, e)
	}
}

func conditionList() string {
	names := make([]string, 0, len(knownConditions))
	for c := range knownConditions {
		names = append(names, string(c))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// ValidateResolved checks the render AFTER every source has had its say -
// tests.yaml, then config.yaml, then the environment.
//
// chartPath and releaseName are required here rather than in Suite.Validate
// because either may be declared in config.yaml: a kit validates several charts,
// so which chart is a run-time fact. Checking tests.yaml alone would force a
// chart path to be written there even when config.yaml supplies it.
func (rc RenderConfig) ValidateResolved() []error {
	var errs []error
	if strings.TrimSpace(rc.ChartPath) == "" {
		errs = append(errs, fmt.Errorf(
			"no chart to render: set chartPath: in config.yaml, render.chartPath in tests.yaml, or HELM_TEST_CHART"))
	}
	if strings.TrimSpace(rc.ReleaseName) == "" {
		errs = append(errs, fmt.Errorf(
			"no release name: set context.releaseName in config.yaml, or render.releaseName in tests.yaml"))
	}
	return errs
}

func declaredNames(ts []Test) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}
