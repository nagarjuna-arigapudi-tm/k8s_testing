package engine

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	yaml "gopkg.in/yaml.v3"
)

// Config is the run-time control file (config.yaml or test-config.json). It does
// two things:
//
//   - disables individual checks by name, so a test can be turned off without
//     editing tests.yaml (the in-line `enabled: false` field is the other way)
//   - excludes specific resources from standards / guardrails, by naming a PATH
//     that identifies the resource and the VALUE to match. Because the path is
//     configurable, you disambiguate at whatever level identifies the resource
//     (metadata.name, a label, an annotation) rather than a fixed field.
//
// Example:
//
//	disabled:
//	  - RouteTargetsMainService
//	standardsExclude:
//	  Deployment:
//	    - path: $.metadata.name
//	      value: my-app-worker
//	guardrailsExclude:
//	  Deployment:
//	    - $.metadata.labels['app.kubernetes.io/component']=sidecar   # shorthand
type Config struct {
	// Platform the run targets: "openshift" (default) or "kubernetes". A test
	// that declares the other platform is skipped. HELM_TEST_PLATFORM overrides
	// this, so a CI matrix can run both without editing the file.
	Platform string `yaml:"platform,omitempty"`
	// LogLevel is silent | error | warn (default) | info | debug | trace.
	// HELM_TEST_LOG_LEVEL overrides it. See logging.go.
	LogLevel string `yaml:"logLevel,omitempty"`
	// LogFile sends log output to a file instead of stderr. Relative paths are
	// relative to the working directory. HELM_TEST_LOG_FILE overrides it.
	LogFile string `yaml:"logFile,omitempty"`

	// Audit turns the per-check audit trail on. Independent of LogLevel - see
	// audit.go. HELM_TEST_AUDIT (1/true/yes/on, or 0/false/no/off) overrides it.
	Audit *bool `yaml:"audit,omitempty"`
	// AuditFile is where the trail is written; default audit.log in the kit
	// directory. HELM_TEST_AUDIT_FILE overrides it.
	AuditFile string `yaml:"auditFile,omitempty"`

	// ChartPath points the whole run at a chart, overriding tests.yaml's
	// render.chartPath. HELM_TEST_CHART still outranks it.
	//
	// It lives here because the chart is a RUN-TIME fact, not a property of the
	// checks: one kit validates several charts, and a build should not have to
	// edit tests.yaml to say which one. A relative path is resolved against the
	// kit directory, the same as everything else here.
	//
	// The hazard this closes: the kit ships a sample chart, so a build that
	// forgets to say which chart to use renders THE SAMPLE and reports a
	// confident, entirely irrelevant result. The resolved chart is now printed
	// in every run summary for the same reason.
	ChartPath string `yaml:"chartPath,omitempty"`

	// MutationTests turns mutation testing on. Default OFF.
	//
	// Mutation testing renders the chart once per mutation, so it is slower than
	// the suite it validates - it belongs in a nightly or pre-release job rather
	// than in every build. It is also a test OF THE CHECKS, not of the chart, so
	// a build gating on chart correctness does not need it.
	//
	// HELM_TEST_MUTATIONS (1/true/yes/on | 0/false/no/off) overrides this.
	//
	// Off by default is a deliberate choice, and the run says so rather than
	// staying quiet about it: the summary reports "disabled (config)", so nobody
	// concludes the checks were validated when they were not.
	MutationTests *bool `yaml:"mutationTests,omitempty"`

	// Set is the --set block for the base render: values pinned so the render is
	// deterministic rather than at the mercy of the chart's own defaults.
	// It lives here, not in tests.yaml, because it decides HOW the chart renders;
	// tests.yaml says only WHAT to assert.
	Set map[string]string `yaml:"set,omitempty"`

	// AlwaysSet names Set keys that survive valuesFilesOnly. A key that SELECTS
	// WHAT RENDERS (which kind) is harness wiring, not a value under test -
	// dropping it renders a different object and every check then looks for
	// something that is not there.
	AlwaysSet []string `yaml:"alwaysSet,omitempty"`

	// TestRenders gives ONE check its own render, keyed by check name. A check
	// that needs a manifest the base render does not produce says so here rather
	// than in tests.yaml, so the suite file stays assertions only.
	//
	// The key is the check's name as written in tests.yaml. Per-kind copies
	// (Name/StatefulSet) inherit it, so one entry covers all of them.
	TestRenders map[string]TestRender `yaml:"testRenders,omitempty"`

	// KeyValueLists names manifest fields that are LISTS of {name, value}
	// objects but may be written as a MAP in standards/guardrails. Empty means
	// engine.DefaultKeyValueLists (env).
	KeyValueLists []string `yaml:"keyValueLists,omitempty"`

	// KindGroups names sets of manifest kinds that relations.yaml can reference
	// as "@name", so the list of pod-carrying kinds is declared ONCE instead of
	// repeated in every relation - which is how one of them ends up missing a
	// kind. Empty means engine.DefaultKindGroups.
	KindGroups map[string][]string `yaml:"kindGroups,omitempty"`

	// ValuesFiles names the values files for this run, replacing whatever
	// tests.yaml declares. Applied in order - the LAST file wins where the same
	// key appears in more than one. HELM_TEST_VALUES overrides it.
	ValuesFiles StringList `yaml:"valuesFiles,omitempty"`
	// ValuesFilesOnly drops the suite-wide `set:` so those files are
	// authoritative. Without it, --set beats every -f and a values file can
	// appear to do nothing. Keys in render.alwaysSet survive.
	ValuesFilesOnly bool `yaml:"valuesFilesOnly,omitempty"`

	// Context is the template context for tests.yaml: release name, the workload
	// profile, and any free-form Values. It lives here rather than in a file of
	// its own - one run-time control file is easier to keep straight than two,
	// and every field in it is run-time control.
	Context *Context `yaml:"context,omitempty"`

	// Only, when non-empty, is a WHITELIST: nothing runs unless it matches.
	// `disabled` is the right tool for turning a few checks off; `only` is the
	// right tool for the opposite - running a handful without listing the
	// hundred you do not want. Both accept a trailing "*" as a prefix wildcard,
	// so "guardrail/*" or "Container*" work.
	Only              []string                 `yaml:"only,omitempty"`
	Disabled          []string                 `yaml:"disabled,omitempty"`
	StandardsExclude  map[string]ExclusionList `yaml:"standardsExclude,omitempty"`
	GuardrailsExclude map[string]ExclusionList `yaml:"guardrailsExclude,omitempty"`
}

// KnownPlatforms are the values `platform:` accepts.
var KnownPlatforms = []string{"openshift", "kubernetes"}

// KindEnv collapses the run to ONE of the kinds declared in context.kinds,
// without editing anything:
//
//	HELM_TEST_KIND=StatefulSet go test
//
// It is the whole reason a run can re-target: every explicit check is written
// against {{ .Kind }} and {{ podSpec }} rather than a literal kind.
const KindEnv = "HELM_TEST_KIND"

// EffectiveContext is the template context for tests.yaml: config.yaml's
// `context:` block, with defaults filled in and HELM_TEST_KIND applied.
func (c *Config) EffectiveContext() *Context {
	ctx := &Context{}
	if c.Context != nil {
		copyCtx := *c.Context
		ctx = &copyCtx
	}
	// HELM_TEST_KIND collapses the run to ONE declared kind, for a quick
	// single-kind run without editing the file. Its profile is kept - the paths
	// belong to the kind, so dropping them would leave the checks pointing at
	// $.spec.template.spec on a CronJob.
	if k := strings.TrimSpace(os.Getenv(KindEnv)); k != "" {
		if p, ok := ctx.Kinds[k]; ok {
			ctx.Kinds = map[string]KindProfile{k: p}
		} else {
			ctx.Kinds = map[string]KindProfile{k: {}}
		}
	}
	ctx.applyDefaults()
	return ctx
}

// EffectivePlatform resolves the platform for this run:
// HELM_TEST_PLATFORM, else config.yaml's `platform:`, else openshift.
func (c *Config) EffectivePlatform() string {
	if p := strings.TrimSpace(os.Getenv("HELM_TEST_PLATFORM")); p != "" {
		return strings.ToLower(p)
	}
	if p := strings.TrimSpace(c.Platform); p != "" {
		return strings.ToLower(p)
	}
	return "openshift"
}

// EffectiveAudit reports whether the per-check audit trail is on:
// HELM_TEST_AUDIT, else config.yaml's `audit:`, else off.
func (c *Config) EffectiveAudit() bool {
	if v := strings.TrimSpace(os.Getenv("HELM_TEST_AUDIT")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return c.Audit != nil && *c.Audit
}

// EffectiveAuditFile resolves where the trail is written:
// HELM_TEST_AUDIT_FILE, else config.yaml's `auditFile:`, else audit.log in the
// kit directory.
// EffectiveMutationTests reports whether mutation testing runs. Absent means
// OFF - see MutationTests.
func (c *Config) EffectiveMutationTests() bool {
	if v := strings.TrimSpace(os.Getenv("HELM_TEST_MUTATIONS")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return c.MutationTests != nil && *c.MutationTests
}

func (c *Config) EffectiveAuditFile() string {
	if p := strings.TrimSpace(os.Getenv("HELM_TEST_AUDIT_FILE")); p != "" {
		return p
	}
	if p := strings.TrimSpace(c.AuditFile); p != "" {
		return p
	}
	return filepath.Join(KitDir(), "audit.log")
}

// EffectiveLogFile resolves the log file: HELM_TEST_LOG_FILE, else config.yaml's
// `logFile:`, else empty (meaning stderr).
func (c *Config) EffectiveLogFile() string {
	if p := strings.TrimSpace(os.Getenv("HELM_TEST_LOG_FILE")); p != "" {
		return p
	}
	return strings.TrimSpace(c.LogFile)
}

// EffectiveLogLevel resolves the level for this run:
// HELM_TEST_LOG_LEVEL, else config.yaml's `logLevel:`, else warn. An
// unparseable name falls back to warn here; Validate is what reports it.
func (c *Config) EffectiveLogLevel() LogLevel {
	for _, name := range []string{os.Getenv("HELM_TEST_LOG_LEVEL"), c.LogLevel} {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if l, err := ParseLogLevel(name); err == nil {
			return l
		}
	}
	return LogWarn
}

// Exclusion identifies what to skip: EvalPath(Path) yielding a value that
// matches Value (per Match) excludes it from the constraint file.
//
// Match selects how Value is compared against the resolved value(s):
//
//	equals (default)  exact string equality
//	regex             Value is a regular expression (e.g. "^init-" for a prefix)
//
// In the "path=value" shorthand, use "path=~pattern" for a regex match.
type Exclusion struct {
	Path  string `yaml:"path"`
	Value string `yaml:"value"`
	Match string `yaml:"match,omitempty"`
}

// matcher returns a predicate over a single resolved value. It errors on an
// unknown match mode or an uncompilable regex.
func (e Exclusion) matcher() (func(string) bool, error) {
	switch strings.ToLower(strings.TrimSpace(e.Match)) {
	case "", "equals", "equal", "exact":
		want := e.Value
		return func(s string) bool { return s == want }, nil
	case "regex", "regexp", "re":
		re, err := compileRegex(e.Value)
		if err != nil {
			return nil, fmt.Errorf("exclusion %s: invalid regex %q: %w", e.Path, e.Value, err)
		}
		return re.MatchString, nil
	default:
		return nil, fmt.Errorf("exclusion %s: unknown match %q (use equals or regex)", e.Path, e.Match)
	}
}

// matchesAny reports whether any resolved value satisfies the exclusion.
func (e Exclusion) matchesAny(vals []string) bool {
	m, err := e.matcher()
	if err != nil {
		return false // surfaced separately by Config.Validate
	}
	for _, v := range vals {
		if m(v) {
			return true
		}
	}
	return false
}

// ExclusionList is one or more exclusions; a single mapping or "path=value"
// shorthand is accepted as well as a list.
type ExclusionList []Exclusion

func (l *ExclusionList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.SequenceNode {
		var list []Exclusion
		if err := n.Decode(&list); err != nil {
			return err
		}
		*l = list
		return nil
	}
	var one Exclusion
	if err := one.UnmarshalYAML(n); err != nil {
		return err
	}
	*l = ExclusionList{one}
	return nil
}

func (e *Exclusion) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		s := n.Value
		if i := strings.Index(s, "=~"); i >= 0 { // regex shorthand
			e.Path = strings.TrimSpace(s[:i])
			e.Value = strings.Trim(strings.TrimSpace(s[i+2:]), `'"`)
			e.Match = "regex"
			return nil
		}
		eq := strings.Index(s, "=")
		if eq < 0 {
			return fmt.Errorf("exclusion %q must be \"path=value\" or \"path=~regex\"", s)
		}
		e.Path = strings.TrimSpace(s[:eq])
		e.Value = strings.Trim(strings.TrimSpace(s[eq+1:]), `='"`)
		return nil
	}
	type raw struct {
		Path  string `yaml:"path"`
		Value string `yaml:"value"`
		Match string `yaml:"match"`
	}
	var r raw
	if err := n.Decode(&r); err != nil {
		return err
	}
	e.Path, e.Value, e.Match = r.Path, r.Value, r.Match
	return nil
}

// LoadConfig reads config.yaml / test-config.json. A missing file is not an
// error - everything is enabled and nothing is excluded.
func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}
	return &c, nil
}

// Allow reports whether a check name is permitted (not in disabled).
// Allow reports whether a check should run.
//
// `disabled` is checked FIRST and wins over `only`: deny beats allow, so
// turning something off cannot be quietly undone by a broad `only` pattern.
// declaredKinds is the kind set used to recognise a "/<Kind>" variant suffix.
func (c *Config) declaredKinds() []string {
	if c.Context == nil {
		return nil
	}
	return c.Context.KindNames()
}

func (c *Config) Allow(name string) bool {
	kinds := c.declaredKinds()
	for _, d := range c.Disabled {
		if matchCheckName(d, name, kinds) {
			return false
		}
	}
	if len(c.Only) == 0 {
		return true
	}
	for _, o := range c.Only {
		if matchCheckName(o, name, kinds) {
			return true
		}
	}
	return false
}

// matchCheckName matches a check name exactly, or by prefix when the pattern
// ends with "*". Deliberately not a full glob: check names contain "." "[" "("
// and "*" already, and a regex-ish matcher over those would surprise more often
// than it would help.
// matchCheckName matches a config pattern against a check name.
//
// A trailing "*" is a prefix wildcard. Beyond that, a pattern naming a check
// also matches every per-workload-kind copy of it: "WorkloadReplicas" selects
// WorkloadReplicas/kind=Deployment and WorkloadReplicas/kind=StatefulSet alike.
// Without that, turning on multi-workload expansion would silently invalidate
// every existing only:/disabled: entry - the names would still be spelled
// correctly and would simply stop matching anything.
func matchCheckName(pattern, name string, kinds []string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == name || pattern == BaseCheckName(name, kinds)
}

// excludeMap picks the right file's exclusions.
func (c *Config) excludeMap(source string) map[string]ExclusionList {
	if source == "guardrail" {
		return c.GuardrailsExclude
	}
	return c.StandardsExclude
}

// ResourceExcluded reports whether the whole resource d is excluded from the
// given source's constraint file. Resource-level exclusions are those whose path
// does NOT traverse a list (no [*]) - e.g. $.metadata.name=my-app-worker skips
// the entire Deployment.
func (c *Config) ResourceExcluded(source, kind string, d Doc) bool {
	for k, list := range c.excludeMap(source) {
		if !kindMatches(k, kind) {
			continue
		}
		for _, ex := range list {
			if isElementExclusion(ex.Path) {
				continue
			}
			vals, err := EvalPath(normalizePath(ex.Path), d.Body)
			if err != nil {
				continue
			}
			if ex.matchesAny(vals) {
				return true
			}
		}
	}
	return false
}

// Validate reports configuration problems (unknown match mode, bad regex) so a
// broken config.yaml fails loudly rather than silently excluding nothing.
func (c *Config) Validate() []error {
	var errs []error
	// Caught here rather than at use: a typo like "openshit" would otherwise
	// silently skip every platform-scoped test instead of running it.
	if p := strings.ToLower(strings.TrimSpace(c.Platform)); p != "" {
		known := false
		for _, k := range KnownPlatforms {
			if p == k {
				known = true
			}
		}
		if !known {
			errs = append(errs, fmt.Errorf("platform %q is not one of %s",
				c.Platform, strings.Join(KnownPlatforms, ", ")))
		}
	}
	if name := strings.TrimSpace(c.LogLevel); name != "" {
		if _, err := ParseLogLevel(name); err != nil {
			errs = append(errs, err)
		}
	}
	for _, m := range []map[string]ExclusionList{c.StandardsExclude, c.GuardrailsExclude} {
		for kind, list := range m {
			for _, ex := range list {
				if strings.TrimSpace(ex.Path) == "" {
					errs = append(errs, fmt.Errorf("%s: exclusion has empty path", kind))
				}
				if _, err := ex.matcher(); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return errs
}

// ElementExclusions returns the element-level exclusions for a kind: those whose
// path traverses a list ([*]), identifying individual list elements (a specific
// container, port, ...) to prune before the constraint is evaluated.
func (c *Config) ElementExclusions(source, kind string) []Exclusion {
	var out []Exclusion
	for k, list := range c.excludeMap(source) {
		if !kindMatches(k, kind) {
			continue
		}
		for _, ex := range list {
			if isElementExclusion(ex.Path) {
				out = append(out, ex)
			}
		}
	}
	return out
}

// isElementExclusion reports whether an exclusion path selects list ELEMENTS
// (contains [*]) rather than a field on the resource root.
func isElementExclusion(path string) bool { return strings.Contains(path, "[*]") }

func normalizePath(path string) string {
	if !strings.HasPrefix(path, "$") {
		return "$." + path
	}
	return path
}

// kindMatches compares kinds case-insensitively and tolerant of a trailing "s"
// (so "Deployments" in the config matches Kind "Deployment").
func kindMatches(a, b string) bool {
	return normalizeKind(a) == normalizeKind(b)
}

func normalizeKind(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	return strings.TrimSuffix(k, "s")
}

// TestRender is one check's render, declared in config.yaml under testRenders.
type TestRender struct {
	Overrides       map[string]string `yaml:"overrides,omitempty"`       // extra --set for this check only
	ValuesPath      StringList        `yaml:"valuesPath,omitempty"`      // extra -f for this check, applied last
	ValuesFilesOnly *bool             `yaml:"valuesFilesOnly,omitempty"` // drop the base `set` for this check
}

// ApplyTestRenders copies config.yaml's per-check render settings onto the
// matching checks. Matching is by BASE name, so one entry covers every per-kind
// copy of a check.
//
// A check's own entry layers ON TOP of whatever its kind's renderOverrides
// already set, so a kind can say what makes it render and a check can still
// override a value within that.
//
// An entry naming a check that does not exist is an ERROR, not a no-op: it is
// almost always a rename or a typo, and silently ignoring it would leave the
// check rendering against the wrong inputs while looking configured.
func ApplyTestRenders(tests []Test, renders map[string]TestRender, kinds, declared []string) []error {
	if len(renders) == 0 {
		return nil
	}
	known := make(map[string]bool, len(declared))
	for _, n := range declared {
		known[BaseCheckName(n, kinds)] = true
	}
	used := map[string]bool{}
	for i := range tests {
		base := BaseCheckName(tests[i].Name, kinds)
		tr, ok := renders[base]
		if !ok {
			continue
		}
		used[base] = true
		tests[i].Overrides = mergeOverrides(tests[i].Overrides, tr.Overrides)
		if len(tr.ValuesPath) > 0 {
			tests[i].ValuesPath = append(StringList{}, tr.ValuesPath...)
		}
		if tr.ValuesFilesOnly != nil {
			v := *tr.ValuesFilesOnly
			tests[i].ValuesFilesOnly = &v
		}
	}
	// An entry is only an error when tests.yaml declares no such check at all.
	// A check that EXISTS but was filtered out of this run - `kinds:` excluded
	// it, or HELM_TEST_KIND narrowed the run - is not a typo, and failing on it
	// would make a single-kind run impossible to configure.
	var errs []error
	for name := range renders {
		if !used[name] && !known[name] {
			errs = append(errs, fmt.Errorf(
				"testRenders: %q does not name any check in tests.yaml", name))
		}
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
	return errs
}

// ExpandRunTemplates expands {{ }} in the values of `set:` and
// `testRenders.*.overrides`, against the same release name the run uses.
//
// These moved out of tests.yaml, which IS template-expanded, so values like
// "{{ .ReleaseName }}-sa" used to resolve for free. config.yaml is not expanded
// as a whole - it DECLARES the context, so expanding it against itself would be
// circular - and a literal "{{ .ReleaseName }}" reaching helm fails with the
// distinctly unhelpful `--set data: key "}" has no value`.
//
// Only these two places are expanded, and only .ReleaseName is in scope: the
// base render has no single kind, so {{ .Kind }} would have no meaning here.
// missingkey=error, so a typo fails at load rather than rendering an empty
// string into a --set.
func (c *Config) ExpandRunTemplates() []error {
	rel := ""
	if c.Context != nil {
		rel = c.Context.ReleaseName
	}
	data := map[string]interface{}{"ReleaseName": rel}
	var errs []error
	expand := func(where, v string) string {
		if !strings.Contains(v, "{{") {
			return v
		}
		tmpl, err := template.New(where).Option("missingkey=error").Parse(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("config.yaml %s: template %q: %w", where, v, err))
			return v
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			errs = append(errs, fmt.Errorf("config.yaml %s: rendering %q: %w", where, v, err))
			return v
		}
		return buf.String()
	}
	for k, v := range c.Set {
		c.Set[k] = expand("set."+k, v)
	}
	for name, tr := range c.TestRenders {
		for k, v := range tr.Overrides {
			tr.Overrides[k] = expand("testRenders."+name+".overrides."+k, v)
		}
	}
	return errs
}
