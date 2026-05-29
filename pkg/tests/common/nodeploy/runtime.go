package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:          "health_endpoint_vs_probes",
		Name:        "Health endpoints match probe configuration",
		Description: "Liveness/readiness probes must target endpoints that exist in the application (from app_params.health_endpoints).",
		Category:    framework.CategoryNoDeploy,
		Run:         healthEndpointVsProbes,
	})

	framework.Register(framework.Test{
		ID:          "entrypoint_cmd_vs_startup",
		Name:        "Entrypoint/CMD align with startup timing",
		Description: "If startup probes are declared, entrypoint/cmd must be capable of executing them without timing out.",
		Category:    framework.CategoryNoDeploy,
		Run:         entrypointCmdVsStartup,
	})

	framework.Register(framework.Test{
		ID:          "init_container_dependencies",
		Name:        "Init container side effects are mounted",
		Description: "If init containers are present, they must produce artifacts that are mounted by main containers (via shared volumeMounts).",
		Category:    framework.CategoryNoDeploy,
		Run:         initContainerDependencies,
	})
}

func healthEndpointVsProbes(ctx *framework.Context) error {
	endpoints := stringSliceParam(ctx.AppParams, "health_endpoint_vs_probes", "health_endpoints", nil)
	if len(endpoints) == 0 {
		return nil
	}
	endpointSet := map[string]bool{}
	for _, e := range endpoints {
		endpointSet[e] = true
	}

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			check := func(kind string, probe *corev1.Probe) {
				if probe == nil {
					return
				}
				if probe.HTTPGet != nil {
					path := probe.HTTPGet.Path
					if path != "" && !endpointSet[path] {
						violations = append(violations, fmt.Sprintf(
							"%s/%s container %s: %s probe targets %s which is not in health_endpoints",
							p.Kind, p.Name, c.Name, kind, path))
					}
				}
			}
			check("liveness", c.LivenessProbe)
			check("readiness", c.ReadinessProbe)
			check("startup", c.StartupProbe)
		}
	}
	return joinViolations(violations)
}

func entrypointCmdVsStartup(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if c.StartupProbe == nil {
				continue
			}
			info, err := ctx.Image(c.Image)
			if err != nil {
				return fmt.Errorf("%s/%s container %s: %w", p.Kind, p.Name, c.Name, err)
			}
			if len(info.Entrypoint) == 0 && len(info.Cmd) == 0 {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: startupProbe configured but image has no ENTRYPOINT or CMD",
					p.Kind, p.Name, c.Name))
			}
		}
	}
	return joinViolations(violations)
}

func initContainerDependencies(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		if len(p.PodSpec.InitContainers) == 0 {
			continue
		}
		mainMounts := mountedPaths(flattenVolumeMounts(p.PodSpec.Containers))
		initMountPaths := map[string]bool{}
		for _, ic := range p.PodSpec.InitContainers {
			for _, m := range ic.VolumeMounts {
				if m.MountPath != "" {
					initMountPaths[m.MountPath] = true
				}
			}
		}
		sharedMounts := map[string]bool{}
		for path := range initMountPaths {
			for mainPath := range mainMounts {
				if mainPath == path || strings.HasPrefix(mainPath, path+"/") {
					sharedMounts[path] = true
					break
				}
			}
		}
		if len(initMountPaths) > 0 && len(sharedMounts) == 0 {
			violations = append(violations, fmt.Sprintf(
				"%s/%s: init containers mount volumes (%v) but main containers don't mount them",
				p.Kind, p.Name, keysOfMap(initMountPaths)))
		}
	}
	return joinViolations(violations)
}

func flattenVolumeMounts(containers []corev1.Container) []corev1.VolumeMount {
	var mounts []corev1.VolumeMount
	for _, c := range containers {
		mounts = append(mounts, c.VolumeMounts...)
	}
	return mounts
}

func keysOfMap(m map[string]bool) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
