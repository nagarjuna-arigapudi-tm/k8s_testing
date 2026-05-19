// Package config defines the YAML schema consumed by the runner and a
// loader that converts it into structs the framework operates on.
package config

// Suite is the top-level config object. One YAML file = one Suite.
type Suite struct {
	// SuiteName is a human-readable label echoed in logs and reports.
	SuiteName string `yaml:"suite_name"`

	// App identifies the application under test. Tests registered with
	// App == this value AND tests registered as AppGeneric will be
	// eligible to run.
	App string `yaml:"app"`

	// Environment identifies the target cluster flavor ("kubernetes",
	// "openshift"). Tests whose Environments field is non-empty are
	// only scheduled when their list includes this value.
	// Defaults to "kubernetes".
	Environment string `yaml:"environment"`

	// Engine selects the framework adapter ("terratest" by default).
	Engine string `yaml:"engine"`

	// Helm describes the chart and how it should be rendered.
	Helm HelmConfig `yaml:"helm"`

	// Tests selects which tests to run, grouped by category. Each entry
	// references a test by ID and may carry per-test params.
	Tests TestSelection `yaml:"tests"`

	// ExplicitDependencies adds dependencies on top of those declared
	// in code. Useful when a config-time decision (e.g. enabling
	// mTLS) changes ordering.
	ExplicitDependencies []DependencyRule `yaml:"explicit_dependencies"`

	// AppParams holds parameters keyed by app then test ID. Tests read
	// from Context.AppParams; the runner copies the right subtree in.
	AppParams map[string]map[string]map[string]interface{} `yaml:"app_params"`

	// Logging controls runner verbosity ("debug", "info", "warn").
	Logging LoggingConfig `yaml:"logging"`
}

// HelmConfig describes a chart to be rendered.
//
// One of ChartPath or ChartRepo must be set. When ChartRepo is set,
// the runner pulls the chart at the configured version into a local
// cache before rendering.
type HelmConfig struct {
	// ChartPath is a local filesystem path to the chart directory.
	ChartPath string `yaml:"chart_path"`

	// ChartRepo references an upstream repository.
	ChartRepo *ChartRepo `yaml:"chart_repo"`

	// ReleaseName is passed to `helm template <name>`.
	ReleaseName string `yaml:"release_name"`

	// Namespace is passed to `helm template --namespace`.
	Namespace string `yaml:"namespace"`

	// ValuesFiles maps to `-f` arguments.
	ValuesFiles []string `yaml:"values_files"`

	// SetValues maps to `--set key=value` overrides.
	SetValues map[string]string `yaml:"set_values"`
}

// ChartRepo points at an upstream helm chart.
type ChartRepo struct {
	URL     string `yaml:"url"`     // https://open-telemetry.github.io/opentelemetry-helm-charts
	Name    string `yaml:"name"`    // open-telemetry
	Chart   string `yaml:"chart"`   // opentelemetry-collector
	Version string `yaml:"version"` // 0.92.0
}

// TestSelection groups selected tests by category.
type TestSelection struct {
	NoDeploy []TestEntry `yaml:"no_deploy"`
	Deploy   []TestEntry `yaml:"deploy"`
}

// TestEntry is one row in the selection. Disabled entries are kept in
// the config (so they can be turned back on with a single flag flip).
type TestEntry struct {
	ID      string                 `yaml:"id"`
	Enabled *bool                  `yaml:"enabled"` // nil => true
	Params  map[string]interface{} `yaml:"params"`
}

// IsEnabled returns whether this entry should run; defaults to true.
func (t TestEntry) IsEnabled() bool {
	return t.Enabled == nil || *t.Enabled
}

// DependencyRule adds an explicit "test X requires test Y" edge.
type DependencyRule struct {
	Test     string   `yaml:"test"`
	Requires []string `yaml:"requires"`
}

// LoggingConfig is intentionally tiny right now.
type LoggingConfig struct {
	Level string `yaml:"level"`
}
