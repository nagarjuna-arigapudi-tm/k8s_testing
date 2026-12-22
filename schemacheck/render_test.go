package schemacheck

import (
	"os/exec"
	"strings"
	"testing"

	"schemacheck/engine"
)

// Chart-level render tests: values-file precedence and the missing-file policy,
// exercised against the real chart.
//
// The chart's own ci/ values files are referenced as "chart:ci/..." so they
// follow the chart. Writing them relative to this file would break the moment a
// build copies the kit into its workspace and points HELM_TEST_CHART elsewhere -
// and it would break as "file not found", not as an obvious wiring error.
//
// ChartPath below is likewise only a default: Render honours HELM_TEST_CHART
// over it.
//
// The pure unit tests for the same code live in engine/values_test.go, next to
// what they test.

func TestRenderLogsMissingValuesFileAndContinues(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not on PATH")
	}
	var logged []string
	restore := engine.SetLogSink(func(l engine.LogLevel, msg string) {
		if l == engine.LogWarn {
			logged = append(logged, msg)
		}
	})
	defer engine.SetLogSink(restore)

	rc := engine.RenderConfig{
		ReleaseName: "my-app",
		ChartPath:   "../my-app-chart",
		ValuesPath: engine.StringList{
			"chart:ci/values-ha.yaml",
			"./NoSuchValues.yaml",
			"chart:ci/values-region.yaml",
		},
	}
	m, err := engine.Render(rc, ".")
	if err != nil {
		t.Fatalf("a missing values file must not stop the render: %v", err)
	}
	if len(m) == 0 {
		t.Fatal("no manifests rendered")
	}
	if len(logged) != 1 {
		t.Fatalf("expected exactly one warning, got %v", logged)
	}
	for _, want := range []string{"NoSuchValues.yaml", "not found", "remaining 2"} {
		if !strings.Contains(logged[0], want) {
			t.Errorf("warning should mention %q, got: %s", want, logged[0])
		}
	}
	// the surviving files still apply in order, so region (the last) wins
	docs, err := m.Select("Deployment", "name=my-app-deployment")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	vals, err := engine.EvalPath("$.spec.replicas", docs[0].Body)
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if len(vals) != 1 || vals[0] != "6" {
		t.Errorf("spec.replicas = %v, want [6] from the last surviving file", vals)
	}
}

// engine.Render must refuse when every declared file is gone, rather than silently
// rendering the chart defaults.
func TestRenderStopsWhenAllValuesFilesMissing(t *testing.T) {
	rc := engine.RenderConfig{
		ReleaseName: "my-app",
		ChartPath:   "../my-app-chart",
		ValuesPath:  engine.StringList{"./NoSuchOne.yaml", "./NoSuchTwo.yaml"},
	}
	_, err := engine.Render(rc, ".")
	if err == nil {
		t.Fatal("expected engine.Render to fail when no declared values file exists")
	}
	if !strings.Contains(err.Error(), "none of the 2 declared values file(s) exist") {
		t.Errorf("error should explain why the run stops, got: %v", err)
	}
}

func TestRenderLastValuesFileWins(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not on PATH")
	}
	base := "."
	ha := "chart:ci/values-ha.yaml"
	region := "chart:ci/values-region.yaml"

	cases := []struct {
		name  string
		files engine.StringList
		want  string
	}{
		{"region last wins", engine.StringList{ha, region}, "6"},
		{"ha last wins (order is what decides)", engine.StringList{region, ha}, "5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rc := engine.RenderConfig{
				ReleaseName: "my-app",
				ChartPath:   "../my-app-chart",
				ValuesPath:  tc.files,
			}
			m, err := engine.Render(rc, base)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			docs, err := m.Select("Deployment", "name=my-app-deployment")
			if err != nil {
				t.Fatalf("select: %v", err)
			}
			vals, err := engine.EvalPath("$.spec.replicas", docs[0].Body)
			if err != nil {
				t.Fatalf("eval: %v", err)
			}
			if len(vals) != 1 || vals[0] != tc.want {
				t.Errorf("spec.replicas = %v, want [%s]", vals, tc.want)
			}
		})
	}
}

// --set must still beat every values file, and splitting the same files across
// the two keys must render identically to declaring them under one.
func TestRenderSetBeatsValuesFilesAndKeysAreEquivalent(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not on PATH")
	}
	base := "."
	ha := "chart:ci/values-ha.yaml"
	region := "chart:ci/values-region.yaml"

	replicas := func(rc engine.RenderConfig) string {
		t.Helper()
		m, err := engine.Render(rc, base)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		docs, err := m.Select("Deployment", "name=my-app-deployment")
		if err != nil {
			t.Fatalf("select: %v", err)
		}
		vals, err := engine.EvalPath("$.spec.replicas", docs[0].Body)
		if err != nil || len(vals) != 1 {
			t.Fatalf("eval: %v (%v)", err, vals)
		}
		return vals[0]
	}

	oneKey := replicas(engine.RenderConfig{ReleaseName: "my-app", ChartPath: "../my-app-chart",
		ValuesPath: engine.StringList{ha, region}})
	splitKeys := replicas(engine.RenderConfig{ReleaseName: "my-app", ChartPath: "../my-app-chart",
		ValuesFiles: engine.StringList{ha}, ValuesPath: engine.StringList{region}})
	if oneKey != splitKeys {
		t.Errorf("splitting across valuesFiles/valuesPath changed the render: %s vs %s", oneKey, splitKeys)
	}

	withSet := replicas(engine.RenderConfig{ReleaseName: "my-app", ChartPath: "../my-app-chart",
		ValuesPath: engine.StringList{ha, region}, Set: map[string]string{"replicaCount": "9"}})
	if withSet != "9" {
		t.Errorf("--set should beat every values file: got %s, want 9", withSet)
	}
}
