package framework

import (
	"fmt"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Context is the per-suite state passed to every Test.Run invocation.
// It carries everything tests need to perform their checks plus a small
// amount of shared cache so e.g. helm rendering and image inspection
// happen only once per suite.
type Context struct {
	// AppName is the application under test (e.g. "otel-collector").
	AppName string

	// ChartPath is the resolved local path to the chart directory.
	ChartPath string

	// ReleaseName is the helm release name used during rendering.
	ReleaseName string

	// Namespace is the target namespace used during rendering.
	Namespace string

	// ValuesFiles lists -f files passed to helm template.
	ValuesFiles []string

	// SetValues is the map of --set overrides.
	SetValues map[string]string

	// AppParams holds app-specific parameters declared in the config
	// file under tests/<test_id>/params or app_params/<app>/<test_id>.
	// Tests read what they need; the framework doesn't interpret these.
	AppParams map[string]interface{}

	// Logger is a minimal logger; engines route this through their own
	// logging (e.g. terratest's t.Log).
	Logger Logger

	// ImageInspector is the configured image-inspection backend.
	ImageInspector ImageInspector

	// HelmRenderer renders the chart to manifests.
	HelmRenderer HelmRenderer

	// shared caches
	mu        sync.Mutex
	manifests []runtime.Object
	images    map[string]*ImageInfo
}

// Logger is a minimal sink for human-readable progress messages.
type Logger interface {
	Logf(format string, args ...interface{})
	Errorf(format string, args ...interface{})
}

// HelmRenderer renders the chart configured on the Context into a list
// of typed Kubernetes objects.
type HelmRenderer interface {
	Render(ctx *Context) ([]runtime.Object, error)
}

// ImageInspector returns metadata about an OCI image reference.
type ImageInspector interface {
	Inspect(ref string) (*ImageInfo, error)
}

// ImageInfo is a backend-agnostic summary of an image's config.
// Only the fields the framework's tests actually use are populated.
type ImageInfo struct {
	Reference    string
	Digest       string
	Architecture string
	OS           string
	User         string   // image USER directive ("" if unset / root)
	ExposedPorts []int    // EXPOSE ports (TCP only at this point)
	Entrypoint   []string // ENTRYPOINT (raw)
	Cmd          []string // CMD (raw)
	Env          []string // ENV entries as KEY=VALUE
	Volumes      []string // declared VOLUME paths
	Labels       map[string]string
}

// Manifests returns the rendered chart's typed objects, rendering on
// first call. Errors from the underlying renderer are returned as-is.
func (c *Context) Manifests() ([]runtime.Object, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.manifests != nil {
		return c.manifests, nil
	}
	if c.HelmRenderer == nil {
		return nil, fmt.Errorf("no HelmRenderer configured on context")
	}
	objs, err := c.HelmRenderer.Render(c)
	if err != nil {
		return nil, err
	}
	c.manifests = objs
	return objs, nil
}

// Image fetches and caches metadata for the given image reference.
func (c *Context) Image(ref string) (*ImageInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.images == nil {
		c.images = map[string]*ImageInfo{}
	}
	if info, ok := c.images[ref]; ok {
		return info, nil
	}
	if c.ImageInspector == nil {
		return nil, fmt.Errorf("no ImageInspector configured on context")
	}
	info, err := c.ImageInspector.Inspect(ref)
	if err != nil {
		return nil, err
	}
	c.images[ref] = info
	return info, nil
}

// PodSpecs walks the rendered manifests and returns every PodSpec it can
// find (Deployment, StatefulSet, DaemonSet, Job, CronJob, Pod). This is
// a convenience for tests that operate on workloads regardless of kind.
func (c *Context) PodSpecs() ([]NamedPodSpec, error) {
	objs, err := c.Manifests()
	if err != nil {
		return nil, err
	}
	return ExtractPodSpecs(objs), nil
}

// NamedPodSpec pairs a PodSpec with the owning object's kind/name so
// failures can be reported with a useful location.
type NamedPodSpec struct {
	Kind    string
	Name    string
	PodSpec *corev1.PodSpec
}
