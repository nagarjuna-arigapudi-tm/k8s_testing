// Command validate checks a tests file against the schemacheck schema without
// rendering the chart or running any test. Use it in CI or a pre-commit hook so
// a malformed tests.yaml is caught before the suite runs.
//
//	go run ./cmd/validate [path/to/tests.yaml]
//
// Exit code 0 means the file is well-formed; 1 means schema problems (each
// printed with the offending test name); 2 means the file could not be read.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"schemacheck/engine"
)

func main() {
	path := engine.SuitePath()
	if len(os.Args) > 1 {
		path = os.Args[1]
	}

	suite, err := engine.LoadSuite(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot read %s: %v\n", path, err)
		os.Exit(2)
	}

	errs := suite.Validate()
	// The chart is never rendered here, but the values files are still checked
	// against disk. A missing one is a warning (the run would skip it); all of
	// them missing is an error (the run would stop).
	missing, err := suite.ValidateValuesFiles(filepath.Dir(path))
	if err != nil {
		errs = append(errs, err)
	}
	for _, m := range missing {
		fmt.Fprintf(os.Stderr, "warning: %s - the suite would skip it\n", m)
	}
	if len(errs) == 0 {
		fmt.Printf("OK: %s is valid (%d tests, %d of %d values file(s) present)\n",
			path, len(suite.Tests),
			len(suite.Render.ValuesList())-len(missing), len(suite.Render.ValuesList()))
		return
	}
	fmt.Fprintf(os.Stderr, "%s: %d schema problem(s):\n", path, len(errs))
	for _, e := range errs {
		fmt.Fprintf(os.Stderr, "  - %v\n", e)
	}
	os.Exit(1)
}
