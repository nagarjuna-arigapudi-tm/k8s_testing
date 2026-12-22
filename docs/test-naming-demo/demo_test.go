package testnamingdemo

import "testing"

// demo_test.go - the entire runner. ONE Go test function. It produces one
// subtest per entry in the Checks table, and each subtest's name is the entry's
// Name field.
//
// Run it and read the output:
//
//   go test -v ./...
//
//   === RUN   TestChecks
//   === RUN   TestChecks/ServiceHealthPortMatchesCollectorHealthPort
//   === RUN   TestChecks/RoleBindingReferencesRenderedRole
//   --- PASS: TestChecks (0.00s)
//       --- PASS: TestChecks/ServiceHealthPortMatchesCollectorHealthPort (0.00s)
//       --- PASS: TestChecks/RoleBindingReferencesRenderedRole (0.00s)
//
// Two differently-named tests, one function. The names came from the DATA.

func TestChecks(t *testing.T) {
	for _, check := range Checks {
		// t.Run's FIRST ARGUMENT is the subtest name. We pass check.Name - a
		// string from the table - so the subtest is named after the data, not
		// after this function. The function is called "TestChecks"; the subtests
		// are called whatever the table says.
		t.Run(check.Name, func(t *testing.T) {
			if msg := check.Assert(); msg != "" {
				t.Errorf("%s: %s", check.Describe, msg)
			}
		})
	}
}
