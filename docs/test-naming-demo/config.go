package testnamingdemo

// config.go - a stand-in for the real helmTests/config.go, cut down to exactly
// what the naming demo needs. Two entries, nothing else.
//
// The whole point: a "test" in this suite is a Check VALUE in this slice, not a
// Go function. The Name field below is what becomes the test's name at run time.

// Check is one assertion. In the real suite this is CrossOverCheck / ValueCheck;
// here it is trimmed to the three fields that matter for naming.
type Check struct {
	// Name is the identity of the check. It is what `go test` prints, what
	// `-run` matches against, and what test-config.json toggles. It has nothing
	// to do with any Go function name.
	Name string

	// Describe leads the failure message.
	Describe string

	// Assert is the check's body. It returns "" on pass, or a failure message.
	// In the real suite this work is done generically by resolveOperand +
	// evaluate; here we inline a trivial comparison so the demo is self-contained.
	Assert func() string
}

// Checks is the table. Adding a "test" means adding an element here - there is
// no new function to write. These two entries deliberately have DIFFERENT names
// even though they will be executed by the SAME Go function.
var Checks = []Check{
	{
		Name:     "ServiceHealthPortMatchesCollectorHealthPort",
		Describe: "the Service health port must equal the collector health_check port",
		Assert: func() string {
			serviceHealthPort := "8081"   // pretend: read from rendered Service
			collectorHealthPort := "8081" // pretend: read from rendered ConfigMap
			if serviceHealthPort != collectorHealthPort {
				return "service " + serviceHealthPort + " != collector " + collectorHealthPort
			}
			return ""
		},
	},
	{
		Name:     "RoleBindingReferencesRenderedRole",
		Describe: "the RoleBinding roleRef must name the Role the chart renders",
		Assert: func() string {
			roleBindingRef := "my-app-role" // pretend: read from rendered RoleBinding
			renderedRole := "my-app-role"   // pretend: read from rendered Role
			if roleBindingRef != renderedRole {
				return "roleRef " + roleBindingRef + " != role " + renderedRole
			}
			return ""
		},
	},
}
