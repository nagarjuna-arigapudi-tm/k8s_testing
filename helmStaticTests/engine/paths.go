package engine

import (
	"os"
	"path/filepath"
)

// Where the data files live.
// ==========================
//
// The data files (tests.yml, standards.yaml, guardrails.yaml, config.yml) sit
// beside the *_test.go files that use them - the "kit" directory you drop next
// to a chart - NOT beside this engine source.
//
// So they resolve against the WORKING DIRECTORY, which `go test` sets to the
// package under test. That is what lets one engine serve many charts: each chart
// gets its own kit directory with its own YAML, and the engine is a shared
// import rather than something copied per chart.
//
// Every path can be overridden, which is what any multi-chart runner uses:
//
//	HELM_TEST_KIT         directory holding the data files (default: .)
//	HELM_TEST_SUITE       tests file      (default: <kit>/tests.yml)
//	HELM_TEST_STANDARDS   standards file  (default: <kit>/standards.yaml)
//	HELM_TEST_GUARDRAILS  guardrails file (default: <kit>/guardrails.yaml)
//	HELM_TEST_CONFIG      config file     (default: <kit>/config.yml)
//	HELM_TEST_CHART       chart directory (default: chartPath in config.yml)

func SuitePath() string      { return kitFile("HELM_TEST_SUITE", "tests.yml") }
func StandardsPath() string  { return kitFile("HELM_TEST_STANDARDS", "standards.yaml") }
func GuardrailsPath() string { return kitFile("HELM_TEST_GUARDRAILS", "guardrails.yaml") }
func ConfigPath() string     { return kitFile("HELM_TEST_CONFIG", "config.yml") }

// KitDir is the directory the data files are read from: HELM_TEST_KIT, else the
// working directory.
func KitDir() string {
	if d := os.Getenv("HELM_TEST_KIT"); d != "" {
		return d
	}
	return "."
}

// kitFile resolves one data file: its own env override wins, then the kit dir.
func kitFile(key, base string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return filepath.Join(KitDir(), base)
}
