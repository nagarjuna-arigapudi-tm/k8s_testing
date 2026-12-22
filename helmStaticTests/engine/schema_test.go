package engine

import (
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// Dotted keys and nested maps must flatten to the same baseline key, and a
// key declared both ways is a duplicate, not a silent overwrite.
func TestBaselineFlattening(t *testing.T) {
	var s Suite
	err := yaml.Unmarshal([]byte(`
BaseLineValues:
  deployment1.spec.replicas: '2'
  statefulset1:
    spec:
      replicas: '3'
  appContainerPort: ['8080', '8081']
tests:
  - {name: t, type: value, condition: Exists, first: {manifest: deployment1, path: $.x}}
`), &s)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for key, want := range map[string][]string{
		"deployment1.spec.replicas":  {"2"},
		"statefulset1.spec.replicas": {"3"},
		"appContainerPort":           {"8080", "8081"},
	} {
		got, err := s.Baseline.Lookup(key)
		if err != nil {
			t.Errorf("Lookup(%s): %v", key, err)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("Lookup(%s) = %v, want %v", key, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("Lookup(%s) = %v, want %v", key, got, want)
			}
		}
	}
	if _, err := s.Baseline.Lookup("deployment1.spec.replicaCount"); err == nil ||
		!strings.Contains(err.Error(), "near misses") {
		t.Errorf("a missing key should error and name near misses, got: %v", err)
	}
}

func TestBaselineRejectsDuplicateKey(t *testing.T) {
	var s Suite
	err := yaml.Unmarshal([]byte(`
BaseLineValues:
  deployment1.spec.replicas: '2'
  deployment1:
    spec:
      replicas: '3'
`), &s)
	if err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Errorf("dotted + nested spellings of one key must be a duplicate error, got: %v", err)
	}
}

func TestExpandPathParams(t *testing.T) {
	params := map[string]string{"Dp_podSpecPath": "$.spec.template.spec"}
	got, err := ExpandPathParams("${Dp_podSpecPath}.containers[*].image", params)
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if want := "$.spec.template.spec.containers[*].image"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := ExpandPathParams("${Ss_podSpecPath}.x", params); err == nil ||
		!strings.Contains(err.Error(), "not declared") {
		t.Errorf("an unknown parameter must error, got: %v", err)
	}
}

// A value test's second is baseline.<key>; a cross test's second is a chart
// location. Anything else is rejected at parse or validation time.
func TestSecondRefParsing(t *testing.T) {
	var s SecondRef
	if err := yaml.Unmarshal([]byte(`baseline.appPort`), &s); err != nil || s.Baseline != "appPort" {
		t.Errorf("baseline ref: got %+v, err %v", s, err)
	}
	var s2 SecondRef
	if err := yaml.Unmarshal([]byte(`{manifest: service1, path: $.metadata.name}`), &s2); err != nil ||
		s2.Element == nil || s2.Element.Manifest != "service1" {
		t.Errorf("element ref: got %+v, err %v", s2, err)
	}
	var s3 SecondRef
	if err := yaml.Unmarshal([]byte(`appPort`), &s3); err == nil {
		t.Error("a bare scalar without the baseline. prefix must be rejected")
	}
}

// Resolve must fail loudly on a dangling alias, baseline key, or render name.
func TestResolveReportsDanglingNames(t *testing.T) {
	cfg := &Config{
		Manifests:   map[string]ManifestRef{"deployment1": {Kind: "Deployment", Name: "d1"}},
		Renders:     map[string]RenderSpec{"metricsOn": {Overrides: map[string]string{"m.e": "true"}}},
		ValuesFiles: map[string]string{},
		PathParams:  map[string]string{"Dp_podSpecPath": "$.spec.template.spec"},
	}
	s := &Suite{
		Baseline: BaselineValues{"appPort": {"8080"}},
		Tests: []Test{
			{Name: "BadAlias", Type: KindValue, Condition: CondEqual,
				First:  Element{Manifest: "deploymentX", Path: "$.x"},
				Second: SecondRef{Baseline: "appPort"}},
			{Name: "BadBaseline", Type: KindValue, Condition: CondEqual,
				First:  Element{Manifest: "deployment1", Path: "$.x"},
				Second: SecondRef{Baseline: "noSuchKey"}},
			{Name: "BadRender", Type: KindValue, Condition: CondEqual, Render: StringList{"noSuchRender"},
				First:  Element{Manifest: "deployment1", Path: "$.x"},
				Second: SecondRef{Baseline: "appPort"}},
			{Name: "Good", Type: KindValue, Condition: CondEqual, Render: StringList{"metricsOn"},
				First:  Element{Manifest: "deployment1", Path: "${Dp_podSpecPath}.y"},
				Second: SecondRef{Baseline: "appPort"}},
		},
	}
	errs := s.Resolve(cfg)
	if len(errs) != 3 {
		t.Fatalf("want 3 resolve errors, got %d: %v", len(errs), errs)
	}
	for _, want := range []string{"deploymentX", "noSuchKey", "noSuchRender"} {
		found := false
		for _, e := range errs {
			if strings.Contains(e.Error(), want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no resolve error mentions %q: %v", want, errs)
		}
	}
	good := s.Tests[3]
	if good.First.Kind != "Deployment" || good.First.Name != "d1" {
		t.Errorf("alias not pinned: %+v", good.First)
	}
	if good.First.Path != "$.spec.template.spec.y" {
		t.Errorf("path param not expanded: %q", good.First.Path)
	}
	if len(good.SecondValues) != 1 || good.SecondValues[0] != "8080" {
		t.Errorf("baseline not resolved: %v", good.SecondValues)
	}
	if good.Overrides["m.e"] != "true" {
		t.Errorf("render not merged: %v", good.Overrides)
	}
}
