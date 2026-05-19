package nodeploy

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:          "image_user_vs_security_context",
		Name:        "Image USER vs securityContext.runAsUser",
		Description: "When the image declares a non-root USER, the pod/container securityContext must not contradict it (e.g. require root).",
		Category:    framework.CategoryNoDeploy,
		Run:         imageUserVsSecurityContext,
	})

	framework.Register(framework.Test{
		ID:          "non_root_image_vs_psa",
		Name:        "Non-root images comply with PSA restricted",
		Description: "Workloads marked as needing PSA-restricted compliance must declare runAsNonRoot and a non-root runAsUser.",
		Category:    framework.CategoryNoDeploy,
		// Config-driven via app_params: requires_psa_restricted: true
		Run: nonRootImageVsPSA,
	})

	framework.Register(framework.Test{
		ID:          "readonly_root_filesystem_compatibility",
		Name:        "ReadOnlyRootFilesystem compatible",
		Description: "When readOnlyRootFilesystem is true, the pod must mount an emptyDir for every write path the image is known to need.",
		Category:    framework.CategoryNoDeploy,
		Run:         readOnlyRootFilesystemCompatibility,
	})

	framework.Register(framework.Test{
		ID:          "capability_app_requirement",
		Name:        "Container capabilities align with app requirements",
		Description: "Capabilities dropped by securityContext must not include any the application is known to require (from app_params).",
		Category:    framework.CategoryNoDeploy,
		Run:         capabilityAppRequirement,
	})
}

// imageUserVsSecurityContext flags a mismatch between the image's USER
// directive and the pod's runAsUser. The classic failure mode this
// guards against is "image runs as 1000, securityContext sets
// runAsUser: 0" or vice-versa, which causes file-permission surprises
// at runtime.
func imageUserVsSecurityContext(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		podSC := p.PodSpec.SecurityContext
		for _, c := range p.PodSpec.Containers {
			info, err := ctx.Image(c.Image)
			if err != nil {
				return fmt.Errorf("%s/%s container %s: %w", p.Kind, p.Name, c.Name, err)
			}
			runAsUser := effectiveRunAsUser(podSC, c.SecurityContext)
			imageUID, imageHasUID := parseImageUserUID(info.User)

			// Both root: fine (might be a problem for another test).
			// Image root + manifest non-root: fine, manifest can demote.
			// Image non-root + manifest root: flag — image likely won't
			//   tolerate running as a different uid.
			if imageHasUID && imageUID != 0 && runAsUser != nil && *runAsUser == 0 {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: image USER=%d but securityContext.runAsUser=0",
					p.Kind, p.Name, c.Name, imageUID))
			}
			// Image non-root, manifest non-root, but UIDs differ:
			// usually wrong — file ownership in the image was set for
			// the image's UID.
			if imageHasUID && imageUID != 0 && runAsUser != nil && *runAsUser != 0 && int64(imageUID) != *runAsUser {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: image USER=%d but securityContext.runAsUser=%d (likely permission mismatch)",
					p.Kind, p.Name, c.Name, imageUID, *runAsUser))
			}
		}
	}
	return joinViolations(violations)
}

func nonRootImageVsPSA(ctx *framework.Context) error {
	required := boolParam(ctx.AppParams, "non_root_image_vs_psa", "requires_psa_restricted", false)
	if !required {
		return nil // test is opt-in via app_params
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		podSC := p.PodSpec.SecurityContext
		for _, c := range p.PodSpec.Containers {
			runAsNonRoot := effectiveRunAsNonRoot(podSC, c.SecurityContext)
			runAsUser := effectiveRunAsUser(podSC, c.SecurityContext)
			if runAsNonRoot == nil || !*runAsNonRoot {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: runAsNonRoot must be true (PSA restricted)",
					p.Kind, p.Name, c.Name))
			}
			if runAsUser == nil || *runAsUser == 0 {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: runAsUser must be set to a non-zero value (PSA restricted)",
					p.Kind, p.Name, c.Name))
			}
		}
	}
	return joinViolations(violations)
}

func readOnlyRootFilesystemCompatibility(ctx *framework.Context) error {
	// write_paths is the union of paths the image must be able to write
	// to. The default list catches common Java/OTel temp dirs; apps add
	// their own via app_params.
	defaults := []string{"/tmp", "/var/tmp"}
	extras := stringSliceParam(ctx.AppParams, "readonly_root_filesystem_compatibility", "write_paths", nil)
	writePaths := append(defaults, extras...)

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if c.SecurityContext == nil || c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem {
				continue // not applicable
			}
			covered := mountedPaths(c.VolumeMounts)
			for _, want := range writePaths {
				if !covered[want] && !hasParentMount(covered, want) {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: readOnlyRootFilesystem=true but no writable mount covers %s",
						p.Kind, p.Name, c.Name, want))
				}
			}
		}
	}
	return joinViolations(violations)
}

func capabilityAppRequirement(ctx *framework.Context) error {
	required := stringSliceParam(ctx.AppParams, "capability_app_requirement", "required_capabilities", nil)
	if len(required) == 0 {
		return nil // nothing to assert
	}
	requiredSet := map[string]bool{}
	for _, r := range required {
		requiredSet[strings.ToUpper(r)] = true
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if c.SecurityContext == nil || c.SecurityContext.Capabilities == nil {
				continue
			}
			for _, drop := range c.SecurityContext.Capabilities.Drop {
				name := strings.ToUpper(string(drop))
				if requiredSet[name] || name == "ALL" {
					missing := name
					if name == "ALL" {
						missing = "ALL (covers required: " +
							strings.Join(required, ",") + ")"
					}
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: capability %s dropped but required by app",
						p.Kind, p.Name, c.Name, missing))
				}
			}
		}
	}
	return joinViolations(violations)
}

// --- helpers --------------------------------------------------------

func effectiveRunAsUser(podSC *corev1.PodSecurityContext, cSC *corev1.SecurityContext) *int64 {
	if cSC != nil && cSC.RunAsUser != nil {
		return cSC.RunAsUser
	}
	if podSC != nil && podSC.RunAsUser != nil {
		return podSC.RunAsUser
	}
	return nil
}

func effectiveRunAsNonRoot(podSC *corev1.PodSecurityContext, cSC *corev1.SecurityContext) *bool {
	if cSC != nil && cSC.RunAsNonRoot != nil {
		return cSC.RunAsNonRoot
	}
	if podSC != nil && podSC.RunAsNonRoot != nil {
		return podSC.RunAsNonRoot
	}
	return nil
}

// parseImageUserUID handles the most common USER directive forms:
//   - "1000"          → 1000, true
//   - "1000:1000"     → 1000, true
//   - "nobody"        → 0, false (name-based, can't resolve here)
//   - ""              → 0, false
func parseImageUserUID(user string) (int, bool) {
	if user == "" {
		return 0, false
	}
	first := user
	if i := strings.Index(user, ":"); i >= 0 {
		first = user[:i]
	}
	n, err := strconv.Atoi(first)
	if err != nil {
		return 0, false
	}
	return n, true
}

func mountedPaths(mounts []corev1.VolumeMount) map[string]bool {
	out := map[string]bool{}
	for _, m := range mounts {
		out[m.MountPath] = true
	}
	return out
}

func hasParentMount(covered map[string]bool, p string) bool {
	for parent := range covered {
		if strings.HasPrefix(p, parent+"/") {
			return true
		}
	}
	return false
}

func boolParam(params map[string]interface{}, _, key string, def bool) bool {
	if v, ok := params[key].(bool); ok {
		return v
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
