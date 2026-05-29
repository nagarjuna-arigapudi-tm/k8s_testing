package deploy

import (
	"fmt"

	"github.com/k8s-testing/ktest/pkg/framework"
)

func init() {
	framework.Register(framework.Test{
		ID:          "application_readiness_endpoint",
		Name:        "Application readiness endpoint responds correctly",
		Description: "GET /ready endpoint must return HTTP 200 when application is ready.",
		Category:    framework.CategoryDeploy,
		Run:         applicationReadinessEndpoint,
	})

	framework.Register(framework.Test{
		ID:          "application_liveness_endpoint",
		Name:        "Application liveness endpoint responds correctly",
		Description: "GET /healthz endpoint must return HTTP 200 when application is alive.",
		Category:    framework.CategoryDeploy,
		Run:         applicationLivenessEndpoint,
	})

	framework.Register(framework.Test{
		ID:          "application_metrics_endpoint",
		Name:        "Metrics endpoint is accessible and valid",
		Description: "GET /metrics endpoint must return valid Prometheus metrics format.",
		Category:    framework.CategoryDeploy,
		Run:         applicationMetricsEndpoint,
	})

	framework.Register(framework.Test{
		ID:          "application_logging_functional",
		Name:        "Application logging is functional",
		Description: "Application logs must be readable via pod logs; log level can be controlled via env vars.",
		Category:    framework.CategoryDeploy,
		Run:         applicationLoggingFunctional,
	})

	framework.Register(framework.Test{
		ID:          "application_config_reloading",
		Name:        "Configuration changes propagate to running application",
		Description: "Updating ConfigMap should trigger config reload without pod restart (if supported).",
		Category:    framework.CategoryDeploy,
		Run:         applicationConfigReloading,
	})

	framework.Register(framework.Test{
		ID:          "graceful_shutdown",
		Name:        "Application handles SIGTERM gracefully",
		Description: "Pod must complete in-flight requests and cleanup resources before terminating.",
		Category:    framework.CategoryDeploy,
		Run:         gracefulShutdown,
	})

	framework.Register(framework.Test{
		ID:          "sidecar_injection_applied",
		Name:        "Sidecar injection completed successfully",
		Description: "If sidecar injector is enabled, sidecars must be injected and running.",
		Category:    framework.CategoryDeploy,
		Run:         sidecarInjectionApplied,
	})

	framework.Register(framework.Test{
		ID:          "init_container_completion",
		Name:        "Init containers complete successfully",
		Description: "All init containers must exit cleanly; main container must not start if init fails.",
		Category:    framework.CategoryDeploy,
		Run:         initContainerCompletion,
	})
}

func applicationReadinessEndpoint(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and HTTP probe to pod endpoint")
}

func applicationLivenessEndpoint(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and HTTP probe to pod endpoint")
}

func applicationMetricsEndpoint(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and metrics endpoint validation")
}

func applicationLoggingFunctional(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and pod log inspection")
}

func applicationConfigReloading(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and ConfigMap update observation")
}

func gracefulShutdown(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and pod termination monitoring")
}

func sidecarInjectionApplied(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and pod inspection for sidecars")
}

func initContainerCompletion(ctx *framework.Context) error {
	return fmt.Errorf("not yet implemented: requires live cluster and pod event monitoring")
}
