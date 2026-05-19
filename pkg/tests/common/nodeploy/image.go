package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
)

func init() {
	framework.Register(framework.Test{
		ID:          "oci_image_digest_pinning",
		Name:        "Container images pinned by digest",
		Description: "Every container image reference must include an @sha256:… digest, not just a tag (which is mutable).",
		Category:    framework.CategoryNoDeploy,
		Run:         ociImageDigestPinning,
	})

	framework.Register(framework.Test{
		ID:          "image_registry_policy",
		Name:        "Images come from approved registries",
		Description: "Every image reference must start with one of the allowed registries declared in app_params.allowed_registries.",
		Category:    framework.CategoryNoDeploy,
		Run:         imageRegistryPolicy,
	})

	framework.Register(framework.Test{
		ID:          "image_labels_present",
		Name:        "Required image labels present",
		Description: "Every image must carry the labels listed in app_params.required_labels (e.g. org.opencontainers.image.source).",
		Category:    framework.CategoryNoDeploy,
		Run:         imageLabelsPresent,
	})

	framework.Register(framework.Test{
		ID:          "image_pull_secret_declared",
		Name:        "imagePullSecrets declared when needed",
		Description: "If the chart references a private registry (any image whose host isn't in app_params.public_registries), at least one imagePullSecret must be set.",
		Category:    framework.CategoryNoDeploy,
		Run:         imagePullSecretDeclared,
	})

	framework.Register(framework.Test{
		ID:          "artifact_manifest_consistency",
		Name:        "Artifact-to-manifest consistency",
		Description: "Sanity sweep: every image referenced in the chart must be resolvable by the image inspector. Catches typos, removed tags, registry mistakes.",
		Category:    framework.CategoryNoDeploy,
		Run:         artifactManifestConsistency,
	})
}

func ociImageDigestPinning(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if !strings.Contains(c.Image, "@sha256:") {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: %s is not pinned by digest",
					p.Kind, p.Name, c.Name, c.Image))
			}
		}
		for _, c := range p.PodSpec.InitContainers {
			if !strings.Contains(c.Image, "@sha256:") {
				violations = append(violations, fmt.Sprintf(
					"%s/%s initContainer %s: %s is not pinned by digest",
					p.Kind, p.Name, c.Name, c.Image))
			}
		}
	}
	return joinViolations(violations)
}

func imageRegistryPolicy(ctx *framework.Context) error {
	allowed := stringSliceParam(ctx.AppParams, "image_registry_policy", "allowed_registries", nil)
	if len(allowed) == 0 {
		// Without a policy this test is a no-op rather than a failure
		// — empty allow-list would be silently dangerous.
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	containerImages(pods, func(p framework.NamedPodSpec, role, name, image string) {
		registry := registryOf(image)
		if !anyPrefix(allowed, registry) {
			violations = append(violations, fmt.Sprintf(
				"%s/%s %s %s: image %s comes from %s (not in allowed list)",
				p.Kind, p.Name, role, name, image, registry))
		}
	})
	return joinViolations(violations)
}

func imageLabelsPresent(ctx *framework.Context) error {
	required := stringSliceParam(ctx.AppParams, "image_labels_present", "required_labels", nil)
	if len(required) == 0 {
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	checked := map[string]bool{}
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if checked[c.Image] {
				continue
			}
			checked[c.Image] = true
			info, err := ctx.Image(c.Image)
			if err != nil {
				return fmt.Errorf("%s/%s container %s: %w", p.Kind, p.Name, c.Name, err)
			}
			for _, r := range required {
				if _, ok := info.Labels[r]; !ok {
					violations = append(violations, fmt.Sprintf(
						"image %s: missing label %s", c.Image, r))
				}
			}
		}
	}
	return joinViolations(violations)
}

func imagePullSecretDeclared(ctx *framework.Context) error {
	public := stringSliceParam(ctx.AppParams, "image_pull_secret_declared", "public_registries",
		[]string{"docker.io", "gcr.io", "ghcr.io", "quay.io", "registry.k8s.io"})

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		needs := false
		for _, c := range p.PodSpec.Containers {
			if !anyPrefix(public, registryOf(c.Image)) {
				needs = true
				break
			}
		}
		if needs && len(p.PodSpec.ImagePullSecrets) == 0 {
			violations = append(violations, fmt.Sprintf(
				"%s/%s: uses non-public registry but declares no imagePullSecrets",
				p.Kind, p.Name))
		}
	}
	return joinViolations(violations)
}

func artifactManifestConsistency(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	checked := map[string]bool{}
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if checked[c.Image] {
				continue
			}
			checked[c.Image] = true
			if _, err := ctx.Image(c.Image); err != nil {
				violations = append(violations, fmt.Sprintf(
					"image %s: not resolvable (%v)", c.Image, err))
			}
		}
	}
	return joinViolations(violations)
}

// --- helpers --------------------------------------------------------

// containerImages iterates over every container in every pod, invoking
// `fn` with role = "container" / "initContainer".
func containerImages(pods []framework.NamedPodSpec, fn func(p framework.NamedPodSpec, role, name, image string)) {
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			fn(p, "container", c.Name, c.Image)
		}
		for _, c := range p.PodSpec.InitContainers {
			fn(p, "initContainer", c.Name, c.Image)
		}
	}
}

// registryOf returns the registry host portion of an image reference.
// Image refs without an explicit registry implicitly target Docker Hub.
func registryOf(image string) string {
	// Strip @digest and :tag from the right.
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if i := strings.LastIndex(image, ":"); i >= 0 {
		// Only treat as tag if there's no slash to the right
		// ("host:5000/repo" is not a tag).
		if !strings.ContainsAny(image[i:], "/") {
			image = image[:i]
		}
	}
	// First path segment is the registry only if it has '.', ':' or
	// equals "localhost"; otherwise it's a repo on docker.io.
	first := image
	if i := strings.Index(image, "/"); i >= 0 {
		first = image[:i]
	}
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return first
	}
	return "docker.io"
}

func anyPrefix(prefixes []string, s string) bool {
	for _, p := range prefixes {
		if s == p || strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
