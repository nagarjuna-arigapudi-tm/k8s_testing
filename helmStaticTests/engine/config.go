package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Config is config.yml - CONFIGURATION ONLY. Nothing in this file is a test;
// tests live in tests.yml and only there. What this file declares:
//
//   - which chart renders, under what release name, on which platform
//   - the base --set block that pins the render
//   - manifests:   the manifest ALIASES tests refer to (deployment1, service2, ...)
//     so a chart with two Deployments disambiguates them ONCE, here
//   - pathParams:  named JSONPath fragments (Dp_podSpecPath, Ss_replicasPath, ...)
//     referenced from tests.yml as ${Dp_podSpecPath} - one specific parameter
//     per manifest kind, never a generic one
//   - valuesFiles: every values-file location, NAMED. This is the ONLY place a
//     values-file path may be written; everything else references the name
//   - renders:     named render variants (extra --set / values files) that a
//     test selects with `render: [name, ...]`
//   - only/disabled, standardsExclude/guardrailsExclude, logging, audit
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

	// ChartPath points the run at a chart. HELM_TEST_CHART outranks it. A
	// relative path resolves against the kit directory.
	ChartPath string `yaml:"chartPath,omitempty"`

	// ReleaseName is the name helm renders under. Manifest names in `manifests:`
	// and the policy files' {{ .Release.Name }} must agree with it.
	ReleaseName string `yaml:"releaseName,omitempty"`

	// Set is the --set block for the base render: values pinned so the render is
	// deterministic rather than at the mercy of the chart's own defaults.
	Set map[string]string `yaml:"set,omitempty"`

	// AlwaysSet names Set keys that survive valuesFilesOnly. A key that SELECTS
	// WHAT RENDERS (which kind) is harness wiring, not a value under test -
	// dropping it renders a different object and every check then looks for
	// something that is not there.
	AlwaysSet []string `yaml:"alwaysSet,omitempty"`

	// Manifests declares the aliases tests.yml uses to name ONE rendered object:
	//
	//	manifests:
	//	  deployment1: {kind: Deployment, name: my-app-deployment}
	//	  deployment2: {kind: Deployment, name: my-app-worker}
	//
	// The alias pins BOTH the kind and the metadata.name, so two objects of the
	// same kind are told apart by number (deployment1, deployment2) and a test
	// never carries a filter of its own.
	Manifests map[string]ManifestRef `yaml:"manifests,omitempty"`

	// PathParams are named JSONPath fragments, referenced from tests.yml as
	// ${name}. The names are SPECIFIC by convention - a kind prefix per
	// parameter, never a generic name shared across kinds:
	//
	//	Dp_podSpecPath: $.spec.template.spec     # Deployment's pod spec
	//	Ss_podSpecPath: $.spec.template.spec     # StatefulSet's pod spec
	//	Ds_podSpecPath: $.spec.template.spec     # DaemonSet's pod spec
	//	Dp_replicasPath: $.spec.replicas
	//	Ss_replicasPath: $.spec.replicas
	//	                                         # (no Ds_replicasPath: a
	//	                                         #  DaemonSet has no replicas)
	//
	// Two kinds sharing a value is a fact about today's charts, not a licence to
	// merge the parameters: when a kind's path moves, only its own parameter
	// changes and only its own tests follow.
	PathParams map[string]string `yaml:"pathParams,omitempty"`

	// ValuesFiles NAMES every values-file location used anywhere in the suite.
	// This is the ONLY place such a path may be written - tests.yml and
	// `renders:` reference the NAME, so relocating a file is a one-line change:
	//
	//	valuesFiles:
	//	  haOverlay:     chart:ci/values-ha.yaml
	//	  regionOverlay: chart:ci/values-region.yaml
	//
	// Each location names exactly one place: <relative> is the kit directory,
	// <absolute> is exactly that, chart:<path> is under the chart root.
	ValuesFiles map[string]string `yaml:"valuesFiles,omitempty"`

	// Renders are named render variants. A test that cannot be answered from the
	// base render selects one or more with `render: [name, ...]`; later entries
	// win where they overlap, and their values files apply after the base ones.
	Renders map[string]RenderSpec `yaml:"renders,omitempty"`

	// KeyValueLists names manifest fields that are LISTS of {name, value}
	// objects but may be written as a MAP in standards/guardrails. Empty means
	// engine.DefaultKeyValueLists (env).
	KeyValueLists []string `yaml:"keyValueLists,omitempty"`

	// KindGroups names sets of manifest kinds that a `relations:` block in
	// standards.yaml / guardrails.yaml references as "@name", so the list of
	// pod-carrying kinds is declared ONCE. Empty means engine.DefaultKindGroups.
	KindGroups map[string][]string `yaml:"kindGroups,omitempty"`

	// Only, when non-empty, is a WHITELIST: nothing runs unless it matches.
	// `disabled` is checked first and wins, so deny beats allow. Both accept a
	// trailing "*" as a prefix wildcard.
	Only              []string                 `yaml:"only,omitempty"`
	Disabled          []string                 `yaml:"disabled,omitempty"`
	StandardsExclude  map[string]ExclusionList `yaml:"standardsExclude,omitempty"`
	GuardrailsExclude map[string]ExclusionList `yaml:"guardrailsExclude,omitempty"`
}

// ManifestRef pins an alias to one rendered object: its kind and its
// metadata.name.
type ManifestRef struct {
	Kind string `yaml:"kind"`
	Name string `yaml:"name"`
}

// RenderSpec is one named render variant.
type RenderSpec struct {
	// Overrides are extra --set entries layered on the base `set:` (they win).
	Overrides map[string]string `yaml:"overrides,omitempty"`
	// ValuesFiles are NAMES from Config.ValuesFiles - never paths.
	ValuesFiles StringList `yaml:"valuesFiles,omitempty"`
	// ValuesFilesOnly drops the base `set:` (keys in alwaysSet survive) so the
	// values files are authoritative.
	ValuesFilesOnly *bool `yaml:"valuesFilesOnly,omitempty"`
}

// KnownPlatforms are the values `platform:` accepts.
var KnownPlatforms = []string{"openshift", "kubernetes"}

// EffectivePlatform resolves the platform for this run:
// HELM_TEST_PLATFORM, else config.yml's `platform:`, else openshift.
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
// HELM_TEST_AUDIT, else config.yml's `audit:`, else off.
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
// HELM_TEST_AUDIT_FILE, else config.yml's `auditFile:`, else audit.log in the
// kit directory.
func (c *Config) EffectiveAuditFile() string {
	if p := strings.TrimSpace(os.Getenv("HELM_TEST_AUDIT_FILE")); p != "" {
		return p
	}
	if p := strings.TrimSpace(c.AuditFile); p != "" {
		return p
	}
	return filepath.Join(KitDir(), "audit.log")
}

// EffectiveLogFile resolves the log file: HELM_TEST_LOG_FILE, else config.yml's
// `logFile:`, else empty (meaning stderr).
func (c *Config) EffectiveLogFile() string {
	if p := strings.TrimSpace(os.Getenv("HELM_TEST_LOG_FILE")); p != "" {
		return p
	}
	return strings.TrimSpace(c.LogFile)
}

// EffectiveLogLevel resolves the level for this run:
// HELM_TEST_LOG_LEVEL, else config.yml's `logLevel:`, else warn. An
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

// BaseRenderConfig is the render every test shares unless it names a render
// variant: the configured chart, release, and --set block, with no values files
// declared (so the chart's own values.yaml is used, named explicitly).
func (c *Config) BaseRenderConfig() RenderConfig {
	return RenderConfig{
		ReleaseName: c.ReleaseName,
		ChartPath:   c.ChartPath,
		Set:         c.Set,
		AlwaysSet:   c.AlwaysSet,
	}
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

// LoadConfig reads config.yml. A missing file is not an error - everything is
// enabled and nothing is excluded.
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

// Allow reports whether a check should run.
//
// `disabled` is checked FIRST and wins over `only`: deny beats allow, so
// turning something off cannot be quietly undone by a broad `only` pattern.
func (c *Config) Allow(name string) bool {
	for _, d := range c.Disabled {
		if matchCheckName(d, name) {
			return false
		}
	}
	if len(c.Only) == 0 {
		return true
	}
	for _, o := range c.Only {
		if matchCheckName(o, name) {
			return true
		}
	}
	return false
}

// matchCheckName matches a check name exactly, or by prefix when the pattern
// ends with "*". Deliberately not a full glob: check names contain "." "[" "("
// and "*" already, and a regex-ish matcher over those would surprise more often
// than it would help.
func matchCheckName(pattern, name string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == name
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

// pathParamName restricts parameter names to something ${...} can carry
// unambiguously.
var pathParamName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// Validate reports configuration problems so a broken config.yml fails loudly
// rather than silently excluding nothing or rendering the wrong thing.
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
	for alias, ref := range c.Manifests {
		if strings.TrimSpace(ref.Kind) == "" {
			errs = append(errs, fmt.Errorf("manifests.%s: kind is required", alias))
		}
		if strings.TrimSpace(ref.Name) == "" {
			errs = append(errs, fmt.Errorf("manifests.%s: name is required", alias))
		}
	}
	for name, p := range c.PathParams {
		if !pathParamName.MatchString(name) {
			errs = append(errs, fmt.Errorf("pathParams.%s: parameter names must match %s", name, pathParamName))
		}
		if strings.TrimSpace(p) == "" {
			errs = append(errs, fmt.Errorf("pathParams.%s: value is empty", name))
		}
	}
	for name, loc := range c.ValuesFiles {
		if strings.TrimSpace(loc) == "" {
			errs = append(errs, fmt.Errorf("valuesFiles.%s: location is empty", name))
		}
	}
	// A render may only reference values files by NAME - the name must exist.
	for rname, spec := range c.Renders {
		for _, vf := range spec.ValuesFiles {
			if _, ok := c.ValuesFiles[vf]; !ok {
				errs = append(errs, fmt.Errorf(
					"renders.%s: values file %q is not declared under valuesFiles: (locations are written there and referenced by name)",
					rname, vf))
			}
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
	sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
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
