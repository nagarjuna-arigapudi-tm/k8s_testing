package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Load parses the YAML at path into a Suite and applies defaults.
// It performs lightweight validation (chart source set, app non-empty);
// deeper validation happens once the runner has consulted the registry.
func Load(path string) (*Suite, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	var s Suite
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	applyDefaults(&s)
	if err := validate(&s); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	return &s, nil
}

func applyDefaults(s *Suite) {
	if s.Engine == "" {
		s.Engine = "terratest"
	}
	if s.Environment == "" {
		s.Environment = "kubernetes"
	}
	if s.Helm.ReleaseName == "" {
		s.Helm.ReleaseName = "test-release"
	}
	if s.Helm.Namespace == "" {
		s.Helm.Namespace = "default"
	}
	if s.Logging.Level == "" {
		s.Logging.Level = "info"
	}
}

func validate(s *Suite) error {
	if s.App == "" {
		return fmt.Errorf("app is required")
	}
	switch s.Environment {
	case "kubernetes", "openshift":
		// known
	default:
		return fmt.Errorf("environment must be one of: kubernetes, openshift (got %q)", s.Environment)
	}
	if s.Helm.ChartPath == "" && s.Helm.ChartRepo == nil {
		return fmt.Errorf("helm.chart_path or helm.chart_repo is required")
	}
	if s.Helm.ChartRepo != nil {
		r := s.Helm.ChartRepo
		if r.URL == "" || r.Name == "" || r.Chart == "" {
			return fmt.Errorf("helm.chart_repo requires url, name, and chart")
		}
	}
	// Test selection may be empty; the runner reports nothing-to-do
	// rather than failing here so users can iteratively enable tests.
	return nil
}
