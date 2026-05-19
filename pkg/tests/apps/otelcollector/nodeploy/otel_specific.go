// Package nodeploy holds app-specific (otel-collector) tests that don't
// need a cluster. They run against the rendered chart and any
// ConfigMap-embedded collector configuration.
//
// These tests register themselves under App = "otel-collector"; the
// runner only schedules them when that app is selected in config.
package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

const App = "otel-collector"

func init() {
	framework.Register(framework.Test{
		ID:          "otel_otlp_ports_present",
		Name:        "OTLP gRPC/HTTP ports declared",
		Description: "The collector exposes the configured OTLP receiver ports (default 4317/grpc, 4318/http) as containerPorts and on the Service.",
		Category:    framework.CategoryNoDeploy,
		App:         App,
		Run:         otelOTLPPortsPresent,
	})

	framework.Register(framework.Test{
		ID:          "otel_pipelines_well_formed",
		Name:        "Collector pipelines wired correctly",
		Description: "Every pipeline's receivers/processors/exporters must be declared in the corresponding top-level sections.",
		Category:    framework.CategoryNoDeploy,
		App:         App,
		Run:         otelPipelinesWellFormed,
	})

	framework.Register(framework.Test{
		ID:          "otel_required_receivers_present",
		Name:        "Required receivers configured",
		Description: "Every receiver listed in app_params.required_receivers must appear in the collector config.",
		Category:    framework.CategoryNoDeploy,
		App:         App,
		Run:         otelRequiredReceiversPresent,
	})

	framework.Register(framework.Test{
		ID:          "otel_required_exporters_present",
		Name:        "Required exporters configured",
		Description: "Every exporter listed in app_params.required_exporters must appear in the collector config.",
		Category:    framework.CategoryNoDeploy,
		App:         App,
		DependsOn:   []string{"otel_pipelines_well_formed"},
		Run:         otelRequiredExportersPresent,
	})
}

// otelOTLPPortsPresent reads the expected OTLP ports from app_params
// (with sane defaults) and confirms they appear on a container and on a
// Service. We don't try to parse the collector config to *infer* which
// ports it should expose; that's a future refinement.
func otelOTLPPortsPresent(ctx *framework.Context) error {
	grpcPort := intParam(ctx.AppParams, "otel_otlp_ports_present", "otlp_grpc_port", 4317)
	httpPort := intParam(ctx.AppParams, "otel_otlp_ports_present", "otlp_http_port", 4318)
	required := []int{grpcPort, httpPort}

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	declared := map[int]bool{}
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			for _, port := range c.Ports {
				declared[int(port.ContainerPort)] = true
			}
		}
	}

	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	svcPorts := map[int]bool{}
	for _, o := range objs {
		if s, ok := o.(*corev1.Service); ok {
			for _, p := range s.Spec.Ports {
				svcPorts[int(p.Port)] = true
			}
		}
	}

	var violations []string
	for _, port := range required {
		if !declared[port] {
			violations = append(violations, fmt.Sprintf(
				"port %d not declared as containerPort", port))
		}
		if !svcPorts[port] {
			violations = append(violations, fmt.Sprintf(
				"port %d not exposed on any Service", port))
		}
	}
	return joinViolations(violations)
}

// otelConfig is what we extract from the collector ConfigMap. We use
// loose typing because the config schema is large and the tests only
// care about a few fields.
type otelConfig struct {
	Receivers  map[string]interface{} `yaml:"receivers"`
	Processors map[string]interface{} `yaml:"processors"`
	Exporters  map[string]interface{} `yaml:"exporters"`
	Extensions map[string]interface{} `yaml:"extensions"`
	Service    struct {
		Pipelines map[string]struct {
			Receivers  []string `yaml:"receivers"`
			Processors []string `yaml:"processors"`
			Exporters  []string `yaml:"exporters"`
		} `yaml:"pipelines"`
	} `yaml:"service"`
}

// loadCollectorConfig hunts for the collector's config — by convention
// the chart ships it in a ConfigMap whose data key is "relay" or
// "config.yaml". The app_params override lets users point at a
// different key (some charts use multiple keys).
func loadCollectorConfig(ctx *framework.Context) (*otelConfig, error) {
	objs, err := ctx.Manifests()
	if err != nil {
		return nil, err
	}
	keyHints := stringSliceParam(ctx.AppParams, "_otel_config_lookup", "config_keys",
		[]string{"relay", "config.yaml", "config"})

	for _, o := range objs {
		cm, ok := o.(*corev1.ConfigMap)
		if !ok {
			continue
		}
		for _, k := range keyHints {
			raw, ok := cm.Data[k]
			if !ok {
				continue
			}
			var cfg otelConfig
			if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
				return nil, fmt.Errorf("ConfigMap %s key %s: %w", cm.Name, k, err)
			}
			return &cfg, nil
		}
	}
	return nil, fmt.Errorf("collector config not found in any ConfigMap (checked keys: %s)",
		strings.Join(keyHints, ", "))
}

func otelPipelinesWellFormed(ctx *framework.Context) error {
	cfg, err := loadCollectorConfig(ctx)
	if err != nil {
		return err
	}
	var violations []string
	for name, p := range cfg.Service.Pipelines {
		if len(p.Receivers) == 0 {
			violations = append(violations, fmt.Sprintf("pipeline %s: no receivers", name))
		}
		if len(p.Exporters) == 0 {
			violations = append(violations, fmt.Sprintf("pipeline %s: no exporters", name))
		}
		for _, r := range p.Receivers {
			if _, ok := cfg.Receivers[r]; !ok {
				violations = append(violations, fmt.Sprintf(
					"pipeline %s: references undeclared receiver %s", name, r))
			}
		}
		for _, pr := range p.Processors {
			if _, ok := cfg.Processors[pr]; !ok {
				violations = append(violations, fmt.Sprintf(
					"pipeline %s: references undeclared processor %s", name, pr))
			}
		}
		for _, e := range p.Exporters {
			if _, ok := cfg.Exporters[e]; !ok {
				violations = append(violations, fmt.Sprintf(
					"pipeline %s: references undeclared exporter %s", name, e))
			}
		}
	}
	return joinViolations(violations)
}

func otelRequiredReceiversPresent(ctx *framework.Context) error {
	required := stringSliceParam(ctx.AppParams, "otel_required_receivers_present", "required_receivers", nil)
	if len(required) == 0 {
		return nil
	}
	cfg, err := loadCollectorConfig(ctx)
	if err != nil {
		return err
	}
	var violations []string
	for _, name := range required {
		if !hasComponent(cfg.Receivers, name) {
			violations = append(violations, fmt.Sprintf("required receiver %s not configured", name))
		}
	}
	return joinViolations(violations)
}

func otelRequiredExportersPresent(ctx *framework.Context) error {
	required := stringSliceParam(ctx.AppParams, "otel_required_exporters_present", "required_exporters", nil)
	if len(required) == 0 {
		return nil
	}
	cfg, err := loadCollectorConfig(ctx)
	if err != nil {
		return err
	}
	var violations []string
	for _, name := range required {
		if !hasComponent(cfg.Exporters, name) {
			violations = append(violations, fmt.Sprintf("required exporter %s not configured", name))
		}
	}
	return joinViolations(violations)
}

// hasComponent treats "kind" and "kind/instance" as equivalent for
// matching purposes — the OTel collector lets you declare multiple
// instances of the same type (e.g. otlp, otlp/secondary).
func hasComponent(set map[string]interface{}, want string) bool {
	for k := range set {
		if k == want || strings.HasPrefix(k, want+"/") {
			return true
		}
	}
	return false
}

// --- shared param helpers ------------------------------------------

func intParam(params map[string]interface{}, _, key string, def int) int {
	switch v := params[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return def
}

func stringSliceParam(params map[string]interface{}, _, key string, def []string) []string {
	raw, ok := params[key].([]interface{})
	if !ok {
		return def
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		if s, ok := r.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// joinViolations mirrors the helper in the common package so
// otel-specific tests can produce identically formatted error output.
func joinViolations(v []string) error {
	if len(v) == 0 {
		return nil
	}
	return fmt.Errorf("%d violation(s):\n  - %s",
		len(v), strings.Join(v, "\n  - "))
}
