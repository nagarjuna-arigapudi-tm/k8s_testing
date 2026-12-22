package engine

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Doc is one rendered Kubernetes object.
type Doc struct {
	Kind string
	Name string
	Body map[string]interface{}
}

// Manifests is every object the chart rendered. A chart may contain several
// resources of the same kind; Select narrows them with a filter.
type Manifests []Doc

// Render runs `helm template` for the chart described by rc and returns every
// rendered object. Paths in rc are resolved relative to baseDir (the directory
// of the tests file) so the data file stays portable.
func Render(rc RenderConfig, baseDir string) (Manifests, error) {
	chart := rc.ResolvedChartPath(baseDir)
	args := []string{"template", rc.ReleaseName, chart}
	// One -f per values file, in declaration order: helm applies them left to
	// right, so the LAST file wins. Existence is checked here, before helm runs:
	// a missing file is logged and skipped, and only "every declared file is
	// missing" stops the run. See values.go.
	valuesFiles, missing, err := rc.ResolveValues(baseDir)
	if err != nil {
		return nil, fmt.Errorf("render values files: %w", err)
	}
	for _, m := range missing {
		logAt(LogWarn, "%s - skipping it, rendering with the remaining %d values file(s)", m, len(valuesFiles))
	}
	for _, vf := range valuesFiles {
		args = append(args, "-f", vf)
	}
	// Deterministic --set ordering keeps the render (and any caching) stable.
	keys := make([]string, 0, len(rc.Set))
	for k := range rc.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--set", k+"="+rc.Set[k])
	}

	logAt(LogDebug, "helm %s", strings.Join(args, " "))

	cmd := exec.Command("helm", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		logAt(LogError, "helm template failed for release %q", rc.ReleaseName)
		return nil, fmt.Errorf("helm template failed: %v\n%s", err, strings.TrimSpace(stderr.String()))
	}
	docs, err := parseManifests(stdout.Bytes())
	if err != nil {
		return nil, err
	}
	logAt(LogInfo, "rendered %s: %d manifests, %d values file(s), %d --set",
		rc.ReleaseName, len(docs), len(valuesFiles), len(rc.Set))
	return docs, nil
}

// parseManifests splits multi-document helm output and decodes each object.
func parseManifests(out []byte) (Manifests, error) {
	dec := yaml.NewDecoder(bytes.NewReader(out))
	var docs Manifests
	for {
		var body map[string]interface{}
		err := dec.Decode(&body)
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, fmt.Errorf("decoding rendered manifest: %w", err)
		}
		if len(body) == 0 {
			continue // empty document between separators
		}
		kind, _ := body["kind"].(string)
		if kind == "" {
			continue
		}
		docs = append(docs, Doc{Kind: kind, Name: metaName(body), Body: body})
	}
	return docs, nil
}

func metaName(body map[string]interface{}) string {
	if md, ok := asMap(body["metadata"]); ok {
		if n, ok := md["name"].(string); ok {
			return n
		}
	}
	return ""
}

// Select returns the documents of the given kind that satisfy filter:
//
//	""/"all"            every resource of that kind
//	"name=<value>"      the resource whose metadata.name equals value
//	"<jsonPath>=<value> the resources where jsonPath yields value
//
// It is not an error for a filter to select several resources - their values
// are unioned by the caller, which is how same-kind resources are handled. It
// IS reported (empty result, non-nil error) when the kind/filter matches none,
// so a mis-pointed test fails loudly instead of silently passing.
func (m Manifests) Select(kind, filter string) ([]Doc, error) {
	var ofKind []Doc
	for _, d := range m {
		if d.Kind == kind {
			ofKind = append(ofKind, d)
		}
	}
	if len(ofKind) == 0 {
		return nil, fmt.Errorf("no %s manifest was rendered", kind)
	}

	f := strings.TrimSpace(filter)
	if f == "" || f == "all" {
		return ofKind, nil
	}

	eq := strings.Index(f, "=")
	lhs := strings.TrimSpace(f[:eq])
	want := strings.TrimSpace(f[eq+1:])
	path := lhs
	if lhs == "name" {
		path = "$.metadata.name"
	}

	var matched []Doc
	for _, d := range ofKind {
		vals, err := EvalPath(path, d.Body)
		if err != nil {
			return nil, fmt.Errorf("filter %q on %s: %w", filter, kind, err)
		}
		for _, v := range vals {
			if v == want {
				matched = append(matched, d)
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no %s manifest matched filter %q (candidates: %s)", kind, filter, names(ofKind))
	}
	return matched, nil
}

func names(docs []Doc) string {
	ns := make([]string, len(docs))
	for i, d := range docs {
		ns[i] = d.Name
	}
	sort.Strings(ns)
	return strings.Join(ns, ", ")
}

// ResolvedChartPath is the chart directory this render will use.
//
// ApplyRunConfig lets config.yaml settle the two facts that identify a run - WHICH
// chart, under WHAT release name - so a build controls both from the one run-time
// control file instead of editing tests.yaml.
//
// Precedence, highest first:
//
//	HELM_TEST_CHART            env, applied at resolve time
//	config.yaml chartPath      here
//	tests.yaml render.chartPath   the suite's own default
//
// The release name comes from config.yaml's context: block, which is the single
// declaration of it. tests.yaml already writes `releaseName: "{{ .ReleaseName }}"`,
// expanded from that same block, so this changes nothing today - it stops the two
// drifting apart if someone later hardcodes a name in tests.yaml. They MUST agree:
// standards.yaml selectors like containers("{{ .Release.Name }}") are matched
// against manifests helm rendered under that name.
func (rc *RenderConfig) ApplyRunConfig(chartPath, releaseName string, set map[string]string, alwaysSet []string) {
	if len(set) > 0 {
		rc.Set = set
	}
	if len(alwaysSet) > 0 {
		rc.AlwaysSet = alwaysSet
	}
	if strings.TrimSpace(chartPath) != "" {
		rc.ChartPath = chartPath
	}
	if strings.TrimSpace(releaseName) != "" {
		rc.ReleaseName = releaseName
	}
}

// HELM_TEST_CHART wins over tests.yaml's chartPath: a build that copies this kit
// into its workspace cannot know where the chart will sit relative to it, and
// should not have to rewrite a data file to say so. A relative path resolves
// against baseDir (the suite file's directory).
func (rc RenderConfig) ResolvedChartPath(baseDir string) string {
	chart := rc.ChartPath
	if env := os.Getenv("HELM_TEST_CHART"); env != "" {
		chart = env
	}
	if !filepath.IsAbs(chart) {
		chart = filepath.Join(baseDir, chart)
	}
	return chart
}
