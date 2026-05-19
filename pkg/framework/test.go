// Package framework defines the abstractions that decouple individual tests
// from the engine that runs them. Tests are values registered into a global
// registry; engines (terratest, future kuttl/chainsaw adapters, etc.)
// consume that registry to actually execute them.
package framework

// Category classifies a test by whether it requires a deployed workload.
type Category string

const (
	// CategoryNoDeploy marks tests that operate purely on static artifacts
	// (rendered manifests, OCI image metadata, helm chart contents).
	// They need no cluster and no running workload.
	CategoryNoDeploy Category = "no_deploy"

	// CategoryDeploy marks tests that require an actual deployment in a
	// cluster (kind, minikube, or an existing cluster).
	CategoryDeploy Category = "deploy"
)

// AppGeneric is the App value used by tests that apply to any workload.
const AppGeneric = "generic"

// Environment identifies the kind of cluster a test targets. Tests can
// declare which environments they're valid for; the runner filters out
// any test whose Environments list doesn't include the suite's
// Environment. Tests with no Environments listed are environment-
// agnostic and always run.
const (
	EnvKubernetes = "kubernetes"
	EnvOpenShift  = "openshift"
)

// Test is the unit of work the framework runs. It is a pure value (no
// embedded testing.T) so it can be registered at init time and selected
// later from configuration.
type Test struct {
	// ID is the stable identifier referenced from config files
	// (e.g. "exposed_ports_vs_container_ports"). Must be unique across
	// all registered tests within a single binary.
	ID string

	// Name is a short human-readable label.
	Name string

	// Description briefly explains what the test asserts.
	Description string

	// Category determines whether the test needs a deployment.
	Category Category

	// App is the application this test is scoped to. Use AppGeneric for
	// tests that apply to any workload.
	App string

	// DependsOn lists the IDs of tests that must run (and pass) before
	// this one. These are "implicit" dependencies declared by the test
	// author; config files can add explicit ones on top.
	DependsOn []string

	// Environments lists the cluster environments this test is valid
	// for ("kubernetes", "openshift"). Empty means "any environment";
	// the runner will schedule it regardless of suite.Environment.
	// Use this for tests that depend on CRDs or behavior unique to a
	// distribution (e.g. OpenShift Routes, SCCs).
	Environments []string

	// Run executes the test against the given context. Any non-nil error
	// is treated as a failure.
	Run func(ctx *Context) error
}

// AppliesToEnv reports whether this test should run in the given
// environment. Tests without an Environments list apply everywhere.
func (t Test) AppliesToEnv(env string) bool {
	if len(t.Environments) == 0 {
		return true
	}
	for _, e := range t.Environments {
		if e == env {
			return true
		}
	}
	return false
}

// Result captures the outcome of executing a single Test.
type Result struct {
	TestID  string
	Passed  bool
	Skipped bool
	Reason  string // failure or skip reason
}
