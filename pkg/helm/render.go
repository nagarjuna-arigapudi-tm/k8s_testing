// Package helm wraps the helm CLI to render a chart into typed
// Kubernetes objects. We shell out rather than embedding helm's Go API
// because the CLI's behavior is what users observe in production
// pipelines, and embedding pulls in a very large dependency tree.
package helm

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

// Renderer is the default HelmRenderer used by the framework.
//
// It satisfies framework.HelmRenderer.
type Renderer struct {
	// CacheDir is where remote charts are pulled into. Empty means
	// "use a sibling tmp dir next to the cwd".
	CacheDir string
}

var _ framework.HelmRenderer = (*Renderer)(nil)

// Render shells out to `helm template` and decodes the result.
func (r *Renderer) Render(ctx *framework.Context) ([]runtime.Object, error) {
	chartDir := ctx.ChartPath
	if chartDir == "" {
		return nil, fmt.Errorf("helm: ctx.ChartPath is empty")
	}
	if _, err := os.Stat(chartDir); err != nil {
		return nil, fmt.Errorf("helm: chart path %q: %w", chartDir, err)
	}

	args := []string{"template", ctx.ReleaseName, chartDir,
		"--namespace", ctx.Namespace}
	for _, f := range ctx.ValuesFiles {
		args = append(args, "-f", f)
	}
	for k, v := range ctx.SetValues {
		args = append(args, "--set", fmt.Sprintf("%s=%s", k, v))
	}

	cmd := exec.Command("helm", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("helm template failed: %w: %s", err, stderr.String())
	}
	return decodeMultiDoc(stdout.Bytes())
}

// SchemeAddition is a callback that adds extra types to the helm
// decoder's runtime scheme. Packages that introduce CRDs (e.g. the
// OpenShift Route type) call RegisterSchemeAddition from init() so
// their objects come back as typed structs instead of being silently
// dropped.
type SchemeAddition func(*runtime.Scheme) error

var schemeAdditions []SchemeAddition

// RegisterSchemeAddition installs a callback that contributes types to
// the decoder. Call from init(); duplicate registrations are fine.
func RegisterSchemeAddition(fn SchemeAddition) {
	if fn != nil {
		schemeAdditions = append(schemeAdditions, fn)
	}
}

// decodeMultiDoc splits a multi-document YAML stream and decodes each
// recognised kind into its typed struct. Unknown kinds are dropped
// (tests can't act on a runtime.Object they can't introspect anyway).
func decodeMultiDoc(data []byte) ([]runtime.Object, error) {
	scheme := runtime.NewScheme()
	registerKinds(scheme)
	for _, add := range schemeAdditions {
		if err := add(scheme); err != nil {
			return nil, fmt.Errorf("scheme addition: %w", err)
		}
	}
	codec := serializer.NewCodecFactory(scheme).UniversalDeserializer()

	reader := utilyaml.NewYAMLReader(newBufioReader(data))
	var out []runtime.Object
	for {
		doc, err := reader.Read()
		if err != nil {
			break
		}
		doc = bytes.TrimSpace(doc)
		if len(doc) == 0 {
			continue
		}
		// Convert YAML to JSON so the json-tagged decoder works.
		j, err := yaml.YAMLToJSON(doc)
		if err != nil {
			return nil, fmt.Errorf("yaml->json: %w", err)
		}
		obj, _, err := codec.Decode(j, nil, nil)
		if err != nil {
			// Skip kinds we haven't registered. Tests that need them
			// can either register additional kinds or read raw YAML.
			if strings.Contains(err.Error(), "no kind") {
				continue
			}
			return nil, fmt.Errorf("decode: %w", err)
		}
		out = append(out, obj)
	}
	return out, nil
}

// registerKinds adds every type the framework's tests currently
// introspect. Extending this list is cheap — add the import and the
// AddToScheme below.
func registerKinds(s *runtime.Scheme) {
	_ = corev1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	_ = batchv1.AddToScheme(s)
	_ = networkingv1.AddToScheme(s)
	_ = rbacv1.AddToScheme(s)
	// Group-version-kind hints needed by the unstructured fallback.
	_ = schema.GroupVersion{}
}

// ChartPathFor resolves a chart source on disk. If cfg.ChartPath is set
// it is returned untouched (after making it absolute). If cfg.ChartRepo
// is set the chart is pulled into cacheDir and the pulled path is
// returned.
func ChartPathFor(chartPath string, repo *RepoSpec, cacheDir string) (string, error) {
	if chartPath != "" {
		abs, err := filepath.Abs(chartPath)
		if err != nil {
			return "", fmt.Errorf("abs path: %w", err)
		}
		return abs, nil
	}
	if repo == nil {
		return "", fmt.Errorf("neither chartPath nor repo provided")
	}
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "ktest-charts")
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir cache: %w", err)
	}
	dest := filepath.Join(cacheDir, repo.Chart)
	// helm pull --untar fails if the destination already exists. We
	// don't have a cheap way to tell whether the cached copy matches
	// the requested version (the chart's Chart.yaml would have to be
	// parsed), so we always re-pull and clear the destination first.
	// Suites that need stronger caching can set ChartPath to a vendored
	// copy.
	if err := os.RemoveAll(dest); err != nil {
		return "", fmt.Errorf("clear cache: %w", err)
	}
	// helm repo add (idempotent in practice; helm returns an error
	// when already added, which we swallow).
	_ = exec.Command("helm", "repo", "add", repo.Name, repo.URL).Run()
	if err := exec.Command("helm", "repo", "update", repo.Name).Run(); err != nil {
		return "", fmt.Errorf("helm repo update %s: %w", repo.Name, err)
	}
	args := []string{"pull",
		fmt.Sprintf("%s/%s", repo.Name, repo.Chart),
		"--untar",
		"--untardir", cacheDir,
	}
	if repo.Version != "" {
		args = append(args, "--version", repo.Version)
	}
	cmd := exec.Command("helm", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("helm pull: %w: %s", err, stderr.String())
	}
	return dest, nil
}

// RepoSpec is the minimal info we need to pull an upstream chart.
// (Mirror of config.ChartRepo; duplicated here so pkg/helm has no
// dependency on pkg/config.)
type RepoSpec struct {
	URL     string
	Name    string
	Chart   string
	Version string
}
