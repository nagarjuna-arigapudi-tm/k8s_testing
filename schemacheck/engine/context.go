package engine

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
)

// The suite file is rendered as a Go text/template before it is parsed as YAML,
// against the `context:` block of config.yaml, ONCE PER KIND declared in
// context.kinds. That is what lets one set of checks cover a Deployment, a
// StatefulSet and a DaemonSet at the same time without editing a single path:
// the checks say {{ .Kind }} and {{ podSpec }}, and each expansion pins those to
// one kind - so each kind reports its own verdict.
//
// The context lives in a DATA file, not in Go. That is the whole point of this
// package - putting a TestConfig struct back into Go to hold release names and
// paths would undo it.

// KindProfile is the path layout of ONE manifest kind. It is the VALUE of a
// kind-keyed map, so the kind name is the key and never repeated inside:
//
//	kinds:
//	  StatefulSet: {podSpecPath: ..., replicasPath: ...}
//	  DaemonSet:   {podSpecPath: ...}
//
// Same shape as standards.yaml and guardrails.yaml, which key their blocks by
// kind for the same reason: the paths differ per kind, so they travel with it.
type KindProfile struct {
	PodSpecPath   string `yaml:"podSpecPath"`            // $.spec.template.spec (CronJob nests under jobTemplate)
	PodLabelsPath string `yaml:"podLabelsPath"`          // $.spec.template.metadata.labels
	ReplicasPath  string `yaml:"replicasPath,omitempty"` // omitted for kinds with no replicas (DaemonSet, Job)

	// RenderOverrides is what must be --set for this kind to appear at all.
	//
	// Most charts deploy every workload they own in ONE render, and this is
	// empty: all kinds share a single `helm template` and the render cache makes
	// the extra kinds free. It exists for charts where the kind is itself a
	// value - the sample chart picks its primary object with `workload.kind` -
	// so the kind declares what makes it render, instead of every check that
	// touches it repeating the same `overrides:`.
	RenderOverrides map[string]string `yaml:"renderOverrides,omitempty"`
}

// Context is the template context for the suite file. It is declared in
// config.yaml under `context:` - see config.go - rather than in a file of its
// own, so there is one run-time control file rather than two.
type Context struct {
	ReleaseName string `yaml:"releaseName"`

	// Kinds are the manifest kinds the checks target, each with its own paths.
	//
	//	kinds:
	//	  Deployment:  {podSpecPath: ..., replicasPath: $.spec.replicas}
	//	  StatefulSet: {podSpecPath: ..., replicasPath: $.spec.replicas}
	//	  DaemonSet:   {podSpecPath: ...}            # no replicas field
	//
	// Charts deploy more than one kind, so this is a map and not a single
	// object. Every check that references the kind is expanded ONCE PER ENTRY,
	// which is what makes a result attributable: the run reports
	// ContainerImage/StatefulSet, not one verdict covering three objects.
	//
	// The paths are per-kind because they genuinely differ - a CronJob keeps its
	// pod spec under jobTemplate, a DaemonSet has no replicas at all.
	//
	// Entries are processed in sorted key order so a run is reproducible.
	Kinds map[string]KindProfile `yaml:"kinds"`

	ConfigMapConfigKey string            `yaml:"configMapConfigKey,omitempty"`
	Values             map[string]string `yaml:"values,omitempty"` // free-form extras a check may interpolate

	// Kind and profile are set during expansion: they are THIS copy's kind.
	// The suite template sees {{ .Kind }} as "StatefulSet" - a specific kind,
	// never a generic placeholder.
	Kind    string `yaml:"-"`
	profile KindProfile
}

// KindNames is every declared kind, sorted, so expansion order is deterministic
// and two runs of the same chart produce byte-identical audit trails.
func (c *Context) KindNames() []string {
	names := make([]string, 0, len(c.Kinds))
	for k := range c.Kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// forKind returns a copy of the context pinned to one kind, which is what the
// suite template is expanded against.
func (c *Context) forKind(kind string) *Context {
	cp := *c
	cp.Kind = kind
	cp.profile = c.Kinds[kind]
	return &cp
}

// ResourceName is the rendered name of this kind's object: <release>-<kind>,
// lowercased.
func (c *Context) ResourceName() string {
	return c.ReleaseName + "-" + strings.ToLower(c.Kind)
}

// --- path helpers exposed to the template --------------------------------
// These mirror the workload profile so a check never hardcodes a pod path.

func (c *Context) podSpec() string       { return c.profile.PodSpecPath }
func (c *Context) podLabels() string     { return c.profile.PodLabelsPath }
func (c *Context) podContainers() string { return c.profile.PodSpecPath + ".containers[*]" }
func (c *Context) replicas() string      { return c.profile.ReplicasPath }

// containerField is a path to one field on every container of the workload.
func (c *Context) containerField(field string) string {
	return c.podContainers() + "." + field
}

// envValue is a path to the value of a named container env var.
func (c *Context) envValue(name string) string {
	return fmt.Sprintf("%s.env[?(@.name=='%s')].value", c.podContainers(), name)
}

// collectorPath descends into the config embedded in the ConfigMap under the
// configured data key, using the `outer > inner` embedded-document syntax.
func (c *Context) collectorPath(rest string) string {
	return fmt.Sprintf("$.data['%s'] > %s", c.ConfigMapConfigKey, rest)
}

// servicePortField is a path to one field of a named Service port.
func servicePortField(portName, field string) string {
	return fmt.Sprintf("$.spec.ports[?(@.name=='%s')].%s", portName, field)
}

func (c *Context) funcMap() template.FuncMap {
	return template.FuncMap{
		"podSpec":          c.podSpec,
		"podLabels":        c.podLabels,
		"podContainers":    c.podContainers,
		"replicas":         c.replicas,
		"containerField":   c.containerField,
		"envValue":         c.envValue,
		"collectorPath":    c.collectorPath,
		"servicePortField": servicePortField,
		"resourceName":     c.ResourceName,
	}
}

func (c *Context) applyDefaults() {
	if len(c.Kinds) == 0 {
		c.Kinds = map[string]KindProfile{"Deployment": {}}
	}
	for name, p := range c.Kinds {
		// Shared by every kind that keeps its pod spec at $.spec.template.spec.
		// ReplicasPath is deliberately NOT defaulted: a DaemonSet has none, and
		// inventing $.spec.replicas for it would produce a check that looks for
		// a field which cannot exist.
		if p.PodSpecPath == "" {
			p.PodSpecPath = "$.spec.template.spec"
		}
		if p.PodLabelsPath == "" {
			p.PodLabelsPath = "$.spec.template.metadata.labels"
		}
		c.Kinds[name] = p
	}
}

// ValidateContext rejects a context that cannot produce a usable expansion.
func (c *Context) ValidateContext() []error {
	var errs []error
	if len(c.Kinds) == 0 {
		errs = append(errs, fmt.Errorf("context.kinds: at least one kind is required"))
	}
	for _, k := range c.KindNames() {
		if strings.TrimSpace(k) == "" {
			errs = append(errs, fmt.Errorf("context.kinds: a kind name is empty"))
		}
		if c.Kinds[k].PodSpecPath == "" {
			errs = append(errs, fmt.Errorf("context.kinds.%s: podSpecPath is required", k))
		}
	}
	return errs
}

// renderTemplate expands the suite file against the context. missingkey=error
// means a typo like {{ .RelaseName }} fails loudly at load time instead of
// silently rendering "<no value>" into a path.
func (c *Context) renderTemplate(name string, raw []byte) ([]byte, error) {
	tmpl, err := template.New(name).
		Option("missingkey=error").
		Funcs(c.funcMap()).
		Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parsing template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, c); err != nil {
		return nil, fmt.Errorf("rendering template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// The platform for a run is declared in config.yaml (`platform: openshift`) and
// resolved by Config.EffectivePlatform, which lets HELM_TEST_PLATFORM override
// it. See config.go.

// suiteName is used for template error messages.
func suiteName(path string) string { return filepath.Base(path) }
