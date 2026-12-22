// Package engine validates a rendered Helm chart against requirements that
// live entirely in data files - no Go code changes to add, change, or remove a
// check. There are two ways to state a requirement:
//
//   - tests.yml: explicit, named tests, of two types. A "value" test compares
//     ONE location in the rendered chart against a value supplied in the
//     BaseLineValues section of the same file; a "cross" test compares TWO
//     locations in the rendered chart (possibly in different manifest kinds -
//     a Route against a Service, say) that must relate.
//
//   - standards.yaml / guardrails.yaml: manifest-shaped constraint files. Every
//     leaf becomes a DYNAMIC test that checks that EVERY manifest of that kind
//     complies. standards and guardrails are identical in mechanism; keep hard
//     security/safety limits in guardrails and softer conventions in standards.
//
// config.yml is CONFIGURATION ONLY: chart, release, aliases, path parameters,
// named values files, named renders. tests.yml is TESTS ONLY.
package engine

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Kind is what an explicit test compares.
type Kind string

const (
	KindCross Kind = "cross" // first element vs second element, both in the chart
	KindValue Kind = "value" // first element vs a value from tests.yml BaseLineValues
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

// Element is one chart location: a manifest ALIAS (declared in config.yml
// under manifests:, e.g. deployment1, service2) plus a JSONPath into that
// object. The path may reference config.yml pathParams as ${Dp_podSpecPath}.
//
// The alias pins both the kind and the metadata.name, so a chart with two
// Deployments needs no filter here - deployment1 and deployment2 are told
// apart in config.yml, once.
type Element struct {
	Manifest string  `yaml:"manifest"`
	Path     string  `yaml:"path"`
	Extract  Extract `yaml:"extract,omitempty"`

	// Resolved by Suite.Resolve from config.yml - never read from tests.yml.
	Kind string `yaml:"-"` // the alias's kind
	Name string `yaml:"-"` // the alias's metadata.name
}

// BaselinePrefix is how a value test's second parameter references the
// BaseLineValues section: "baseline.<key>".
const BaselinePrefix = "baseline."

// SecondRef is the second parameter of a test.
//
//	value test:  a scalar "baseline.<key>" - the expectation is looked up in
//	             tests.yml's BaseLineValues section
//	cross test:  a mapping {manifest: ..., path: ...} - another chart location
type SecondRef struct {
	Baseline string   // key into BaseLineValues (prefix already stripped)
	Element  *Element // the other chart location of a cross test
}

func (s *SecondRef) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		var ref string
		if err := n.Decode(&ref); err != nil {
			return err
		}
		ref = strings.TrimSpace(ref)
		if !strings.HasPrefix(ref, BaselinePrefix) {
			return fmt.Errorf("line %d: second %q must be %q<key> (a BaseLineValues reference) or a {manifest, path} mapping",
				n.Line, ref, BaselinePrefix)
		}
		key := strings.TrimPrefix(ref, BaselinePrefix)
		if key == "" {
			return fmt.Errorf("line %d: second %q names no BaseLineValues key", n.Line, ref)
		}
		s.Baseline = key
		return nil
	case yaml.MappingNode:
		var el Element
		if err := n.Decode(&el); err != nil {
			return err
		}
		s.Element = &el
		return nil
	default:
		return fmt.Errorf("line %d: second must be a baseline.<key> reference or a {manifest, path} mapping", n.Line)
	}
}

// IsZero reports whether no second parameter was declared at all.
func (s SecondRef) IsZero() bool { return s.Baseline == "" && s.Element == nil }

// Test is a single named assertion in tests.yml.
type Test struct {
	Name        string    `yaml:"name"`
	Type        Kind      `yaml:"type"`
	Enabled     *bool     `yaml:"enabled,omitempty"` // default true when absent
	Description string    `yaml:"description,omitempty"`
	Condition   Condition `yaml:"condition"`
	First       Element   `yaml:"first"`
	Second      SecondRef `yaml:"second,omitempty"`

	// Render names one or more render variants from config.yml `renders:`.
	// Empty means the base render. With several, later entries win where they
	// overlap and their values files apply after earlier ones.
	Render StringList `yaml:"render,omitempty"`

	Platform     string `yaml:"platform,omitempty"`     // "openshift" | "kubernetes"; skipped on the other
	AllowMissing *bool  `yaml:"allowMissing,omitempty"` // a path matching nothing skips instead of failing

	// Filled in by Suite.Resolve - never read from tests.yml. SecondValues is
	// the value test's expectation, resolved out of BaseLineValues; the render
	// fields are the named renders merged.
	SecondValues    []string          `yaml:"-"`
	Overrides       map[string]string `yaml:"-"`
	ValuesPath      StringList        `yaml:"-"`
	ValuesFilesOnly *bool             `yaml:"-"`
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

// RenderConfig tells the renderer how to render the chart under test. Built
// from config.yml (Config.BaseRenderConfig), never read from tests.yml.
type RenderConfig struct {
	ReleaseName string
	ChartPath   string
	ValuesFiles StringList // resolved locations, relative to the kit
	ValuesPath  StringList // same, applied after ValuesFiles
	Set         map[string]string

	// AlwaysSet names `set` keys that survive a render's valuesFilesOnly. A key
	// that SELECTS WHAT RENDERS (which workload kind, say) is harness wiring,
	// not a value under test - dropping it would render a different object.
	AlwaysSet []string
}

// Suite is the whole tests.yml file: the baseline values and the tests.
type Suite struct {
	// Baseline is the BaseLineValues section: every supplied value the value
	// tests compare against, in ONE place. Keys are either json-path-shaped
	// ("deployment1.spec.replicas", nested maps work too and mean the same) or
	// SHORTCUTS ("appContainerPort") whose represented path is stated in a
	// comment beside them. Tests reference both the same way:
	// baseline.<key>.
	Baseline BaselineValues `yaml:"BaseLineValues"`

	Tests []Test `yaml:"tests"`
}

// BaselineValues is the flattened BaseLineValues section: key -> expected
// value set. A nested map flattens to dotted keys, so
//
//	deployment1:
//	  spec:
//	    replicas: "2"
//
// and
//
//	deployment1.spec.replicas: "2"
//
// declare the same key. A scalar leaf is a one-element set; a sequence leaf is
// the set in order (order matters to Range/QuantityRange, whose operands are
// [min, max]).
type BaselineValues map[string][]string

func (b *BaselineValues) UnmarshalYAML(n *yaml.Node) error {
	var raw map[string]interface{}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	out := make(BaselineValues)
	if err := flattenBaseline("", raw, out); err != nil {
		return err
	}
	*b = out
	return nil
}

func flattenBaseline(prefix string, node interface{}, out BaselineValues) error {
	switch v := node.(type) {
	case map[string]interface{}:
		if prefix != "" && len(v) == 0 {
			return fmt.Errorf("BaseLineValues.%s: empty mapping declares no value", prefix)
		}
		for k, child := range v {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			if err := flattenBaseline(key, child, out); err != nil {
				return err
			}
		}
		return nil
	case []interface{}:
		vals := make([]string, 0, len(v))
		for _, e := range v {
			switch e.(type) {
			case map[string]interface{}, []interface{}:
				return fmt.Errorf("BaseLineValues.%s: a value set must be scalars only", prefix)
			}
			vals = append(vals, stringify(normalize(e)))
		}
		return addBaseline(out, prefix, vals)
	case nil:
		return fmt.Errorf("BaseLineValues.%s: value is empty", prefix)
	default:
		return addBaseline(out, prefix, []string{stringify(normalize(v))})
	}
}

func addBaseline(out BaselineValues, key string, vals []string) error {
	if key == "" {
		return fmt.Errorf("BaseLineValues: a value needs a key")
	}
	if _, dup := out[key]; dup {
		return fmt.Errorf("BaseLineValues.%s: declared twice (dotted keys and nested maps flatten to the same key)", key)
	}
	out[key] = vals
	return nil
}

// Lookup resolves one baseline reference. The error names near-miss keys, so a
// typo is a one-line fix instead of a hunt through the section.
func (b BaselineValues) Lookup(key string) ([]string, error) {
	if vals, ok := b[key]; ok {
		return vals, nil
	}
	var near []string
	last := key[strings.LastIndex(key, ".")+1:]
	prefix := ""
	if i := strings.LastIndex(key, "."); i >= 0 {
		prefix = key[:i+1]
	}
	for k := range b {
		kLast := k[strings.LastIndex(k, ".")+1:]
		switch {
		case strings.Contains(k, last) || strings.Contains(key, kLast):
			near = append(near, k)
		case prefix != "" && strings.HasPrefix(k, prefix):
			near = append(near, k) // same path, different leaf
		}
	}
	sort.Strings(near)
	if len(near) > 6 {
		near = near[:6]
	}
	msg := fmt.Sprintf("BaseLineValues has no key %q", key)
	if len(near) > 0 {
		msg += fmt.Sprintf(" (near misses: %s)", strings.Join(near, ", "))
	}
	return nil, fmt.Errorf("%s", msg)
}

// LoadSuite reads tests.yml. Plain YAML - there is NO template expansion: what
// the file says is what runs, and every path parameter is resolved explicitly
// against config.yml by Resolve.
func LoadSuite(path string) (*Suite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading suite %s: %w", path, err)
	}
	var s Suite
	if err := yaml.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("parsing suite %s: %w", path, err)
	}
	return &s, nil
}

// pathParamRef matches a ${name} reference inside a JSONPath.
var pathParamRef = regexp.MustCompile(`\$\{([^}]*)\}`)

// ExpandPathParams substitutes every ${name} in a path from config.yml's
// pathParams. Unknown or malformed references are errors - a parameter that
// silently expanded to nothing would leave the path pointing somewhere else
// while looking configured.
func ExpandPathParams(path string, params map[string]string) (string, error) {
	var errs []string
	out := pathParamRef.ReplaceAllStringFunc(path, func(ref string) string {
		name := strings.TrimSpace(ref[2 : len(ref)-1])
		if !pathParamName.MatchString(name) {
			errs = append(errs, fmt.Sprintf("malformed path parameter reference %q", ref))
			return ref
		}
		if v, ok := params[name]; ok {
			return v
		}
		errs = append(errs, fmt.Sprintf("path parameter %q is not declared in config.yml pathParams", name))
		return ref
	})
	if len(errs) > 0 {
		return "", fmt.Errorf("%s: %s", path, strings.Join(errs, "; "))
	}
	return out, nil
}

// Resolve wires the suite to config.yml: path parameters are expanded, manifest
// aliases are pinned to their kind and name, baseline references are looked up,
// and named renders are merged onto each test. After a clean Resolve a test is
// self-contained and the runner needs no further configuration.
func (s *Suite) Resolve(cfg *Config) []error {
	var errs []error
	add := func(where string, err error) { errs = append(errs, fmt.Errorf("%s: %w", where, err)) }

	resolveElement := func(where string, e *Element) {
		p, err := ExpandPathParams(e.Path, cfg.PathParams)
		if err != nil {
			add(where, err)
		} else {
			e.Path = p
		}
		ref, ok := cfg.Manifests[e.Manifest]
		if !ok {
			aliases := make([]string, 0, len(cfg.Manifests))
			for a := range cfg.Manifests {
				aliases = append(aliases, a)
			}
			sort.Strings(aliases)
			add(where, fmt.Errorf("manifest alias %q is not declared in config.yml manifests: (declared: %s)",
				e.Manifest, strings.Join(aliases, ", ")))
			return
		}
		e.Kind, e.Name = ref.Kind, ref.Name
	}

	for i := range s.Tests {
		t := &s.Tests[i]
		where := t.Name
		if where == "" {
			where = fmt.Sprintf("tests[%d]", i)
		}
		resolveElement(where+".first", &t.First)
		switch {
		case t.Second.Element != nil:
			resolveElement(where+".second", t.Second.Element)
		case t.Second.Baseline != "":
			vals, err := s.Baseline.Lookup(t.Second.Baseline)
			if err != nil {
				add(where+".second", err)
			} else {
				t.SecondValues = vals
			}
		}
		// Named renders merge in declaration order: later overrides win, later
		// values files apply after (so they win too, by helm's own rule).
		for _, rname := range t.Render {
			spec, ok := cfg.Renders[rname]
			if !ok {
				names := make([]string, 0, len(cfg.Renders))
				for n := range cfg.Renders {
					names = append(names, n)
				}
				sort.Strings(names)
				add(where, fmt.Errorf("render %q is not declared in config.yml renders: (declared: %s)",
					rname, strings.Join(names, ", ")))
				continue
			}
			if len(spec.Overrides) > 0 {
				if t.Overrides == nil {
					t.Overrides = map[string]string{}
				}
				for k, v := range spec.Overrides {
					t.Overrides[k] = v
				}
			}
			for _, vf := range spec.ValuesFiles {
				loc, ok := cfg.ValuesFiles[vf]
				if !ok { // also caught by Config.Validate; kept for direct callers
					add(where, fmt.Errorf("render %q values file %q is not declared in config.yml valuesFiles:", rname, vf))
					continue
				}
				t.ValuesPath = append(t.ValuesPath, loc)
			}
			if spec.ValuesFilesOnly != nil && *spec.ValuesFilesOnly {
				v := true
				t.ValuesFilesOnly = &v
			}
		}
	}
	return errs
}

// Validate checks the suite against the schema and returns every problem found.
// Pure shape checks only - anything needing config.yml is Resolve's job.
func (s *Suite) Validate() []error {
	var errs []error
	add := func(format string, a ...interface{}) { errs = append(errs, fmt.Errorf(format, a...)) }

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

		switch t.Type {
		case KindCross, KindValue:
		default:
			add("%s: type must be %q or %q, got %q", where, KindCross, KindValue, t.Type)
		}

		if !knownConditions[t.Condition] {
			add("%s: unknown condition %q (valid: %s)", where, t.Condition, conditionList())
		}

		validateChartElement(where+".first", t.First, add)

		// Exists, Absent and Unique are properties of the first set alone, so
		// they carry no expected value and need no second parameter.
		needsSecond := t.Condition != CondExists && t.Condition != CondAbsent && t.Condition != CondUnique
		switch t.Type {
		case KindValue:
			if t.Second.Element != nil {
				add("%s.second: a value test's second parameter is a baseline reference (baseline.<key>), not a chart location - use type: cross to compare two locations", where)
			}
			if t.Second.Baseline == "" && needsSecond {
				add("%s.second: a value test needs an expectation - second: %s<key>", where, BaselinePrefix)
			}
			if !needsSecond && t.Second.Baseline != "" {
				add("%s.second: condition %s is a property of the first element alone - drop the baseline reference", where, t.Condition)
			}
		case KindCross:
			if t.Second.Baseline != "" {
				add("%s.second: a cross test compares two chart locations - a baseline reference makes it a value test", where)
			}
			if needsSecond {
				if t.Second.Element == nil {
					add("%s.second: a cross test needs a second chart location - {manifest, path}", where)
				} else {
					validateChartElement(where+".second", *t.Second.Element, add)
				}
			}
		}
	}
	return errs
}

func validateChartElement(where string, e Element, add func(string, ...interface{})) {
	if strings.TrimSpace(e.Manifest) == "" {
		add("%s: manifest (an alias from config.yml manifests:) is required", where)
	}
	p := strings.TrimSpace(e.Path)
	if p == "" {
		add("%s: path is required", where)
	} else if !strings.HasPrefix(p, "$") && !strings.HasPrefix(p, "${") {
		add("%s: path must start with $ or a ${pathParam} (got %q)", where, e.Path)
	}
	validateExtract(where, e.Extract, add)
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

// ValidateResolved checks the render AFTER config.yml and the environment have
// had their say.
func (rc RenderConfig) ValidateResolved() []error {
	var errs []error
	if strings.TrimSpace(rc.ChartPath) == "" {
		errs = append(errs, fmt.Errorf(
			"no chart to render: set chartPath: in config.yml, or HELM_TEST_CHART"))
	}
	if strings.TrimSpace(rc.ReleaseName) == "" {
		errs = append(errs, fmt.Errorf(
			"no release name: set releaseName: in config.yml"))
	}
	return errs
}

// ValidateValuesFiles checks the resolved values files against the filesystem
// before anything renders. Only the fatal case is an error: files were declared
// and none of them exist.
func (s *Suite) ValidateValuesFiles(rc RenderConfig, baseDir string) (missing []string, err error) {
	_, missing, err = rc.ResolveValues(baseDir)
	return missing, err
}
