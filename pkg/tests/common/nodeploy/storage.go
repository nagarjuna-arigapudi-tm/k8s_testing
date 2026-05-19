package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:          "declared_volumes_vs_mounted_volumes",
		Name:        "Image VOLUME directives are mounted",
		Description: "Every VOLUME path declared in the image should be backed by a volumeMount, or the image's reliance on persistence is undocumented.",
		Category:    framework.CategoryNoDeploy,
		Run:         declaredVsMountedVolumes,
	})

	framework.Register(framework.Test{
		ID:          "tls_cert_paths_match_mounts",
		Name:        "TLS cert/key paths are mounted",
		Description: "Paths configured for TLS (from app_params.tls_paths) must be covered by a volumeMount in the pod.",
		Category:    framework.CategoryNoDeploy,
		Run:         tlsCertPathsMatchMounts,
	})

	framework.Register(framework.Test{
		ID:          "mounted_secret_file_paths_exist",
		Name:        "Secret/file mount paths used by app",
		Description: "Each app_params.required_paths entry must be served by a volumeMount whose source is a Secret or ConfigMap.",
		Category:    framework.CategoryNoDeploy,
		Run:         mountedSecretFilePathsExist,
	})

	framework.Register(framework.Test{
		ID:          "volume_permissions_vs_security_context",
		Name:        "Volume fsGroup matches expected GID",
		Description: "If app_params.expected_fs_group is set, every pod with persistent storage must declare it.",
		Category:    framework.CategoryNoDeploy,
		Run:         volumePermissionsVsSecurityContext,
	})
}

func declaredVsMountedVolumes(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			info, err := ctx.Image(c.Image)
			if err != nil {
				return fmt.Errorf("%s/%s container %s: %w", p.Kind, p.Name, c.Name, err)
			}
			if len(info.Volumes) == 0 {
				continue
			}
			mounted := mountedPaths(c.VolumeMounts)
			for _, vol := range info.Volumes {
				if !mounted[vol] && !hasParentMount(mounted, vol) {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: image declares VOLUME %s but no matching volumeMount",
						p.Kind, p.Name, c.Name, vol))
				}
			}
		}
	}
	return joinViolations(violations)
}

func tlsCertPathsMatchMounts(ctx *framework.Context) error {
	paths := stringSliceParam(ctx.AppParams, "tls_cert_paths_match_mounts", "tls_paths", nil)
	if len(paths) == 0 {
		return nil // nothing declared, nothing to check
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			mounted := mountedPaths(c.VolumeMounts)
			for _, path := range paths {
				if !mounted[path] && !hasParentMount(mounted, path) {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: TLS path %s not covered by any volumeMount",
						p.Kind, p.Name, c.Name, path))
				}
			}
		}
	}
	return joinViolations(violations)
}

// mountedSecretFilePathsExist requires that a configured path be mounted
// AND that the underlying volume be a Secret or ConfigMap (not an
// emptyDir or hostPath — those would mean the file isn't actually
// provisioned).
func mountedSecretFilePathsExist(ctx *framework.Context) error {
	paths := stringSliceParam(ctx.AppParams, "mounted_secret_file_paths_exist", "required_paths", nil)
	if len(paths) == 0 {
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		volByName := indexVolumes(p.PodSpec.Volumes)
		for _, c := range p.PodSpec.Containers {
			for _, path := range paths {
				vm, ok := findCoveringMount(c.VolumeMounts, path)
				if !ok {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: required path %s not mounted",
						p.Kind, p.Name, c.Name, path))
					continue
				}
				v, ok := volByName[vm.Name]
				if !ok {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: mount references undefined volume %q",
						p.Kind, p.Name, c.Name, vm.Name))
					continue
				}
				if v.Secret == nil && v.ConfigMap == nil && v.Projected == nil {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: path %s served by %s (not Secret/ConfigMap/Projected)",
						p.Kind, p.Name, c.Name, path, describeVolumeSource(v)))
				}
			}
		}
	}
	return joinViolations(violations)
}

func volumePermissionsVsSecurityContext(ctx *framework.Context) error {
	expectedGID, ok := ctx.AppParams["volume_permissions_vs_security_context"].(map[string]interface{})["expected_fs_group"].(int)
	if !ok {
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		if !podHasPersistentVolumes(p.PodSpec) {
			continue
		}
		sc := p.PodSpec.SecurityContext
		if sc == nil || sc.FSGroup == nil || *sc.FSGroup != int64(expectedGID) {
			actual := "<unset>"
			if sc != nil && sc.FSGroup != nil {
				actual = fmt.Sprintf("%d", *sc.FSGroup)
			}
			violations = append(violations, fmt.Sprintf(
				"%s/%s: fsGroup=%s, expected %d",
				p.Kind, p.Name, actual, expectedGID))
		}
	}
	return joinViolations(violations)
}

// --- helpers --------------------------------------------------------

func indexVolumes(vs []corev1.Volume) map[string]corev1.Volume {
	out := map[string]corev1.Volume{}
	for _, v := range vs {
		out[v.Name] = v
	}
	return out
}

func findCoveringMount(mounts []corev1.VolumeMount, path string) (corev1.VolumeMount, bool) {
	var best corev1.VolumeMount
	var found bool
	for _, m := range mounts {
		if m.MountPath == path || strings.HasPrefix(path, m.MountPath+"/") {
			// Prefer the deepest match (most specific mount).
			if !found || len(m.MountPath) > len(best.MountPath) {
				best = m
				found = true
			}
		}
	}
	return best, found
}

func describeVolumeSource(v corev1.Volume) string {
	switch {
	case v.EmptyDir != nil:
		return "emptyDir"
	case v.HostPath != nil:
		return "hostPath"
	case v.PersistentVolumeClaim != nil:
		return "persistentVolumeClaim"
	case v.Secret != nil:
		return "secret"
	case v.ConfigMap != nil:
		return "configMap"
	case v.Projected != nil:
		return "projected"
	}
	return "unknown"
}

func podHasPersistentVolumes(spec *corev1.PodSpec) bool {
	for _, v := range spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			return true
		}
	}
	return false
}
