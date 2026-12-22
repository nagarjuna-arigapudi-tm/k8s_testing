package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// parseStandards writes a constraint file and parses it, returning the generated
// paths keyed by the compact label a test would carry.
func parseStandards(t *testing.T, body string) map[string]Entry {
	t.Helper()
	p := filepath.Join(t.TempDir(), "standards.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ParseConstraintFile(p, map[string]interface{}{}, nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out := map[string]Entry{}
	for _, e := range entries {
		out[PathLabel(e.Path)] = e
	}
	return out
}

// env is a LIST of {name, value} in the manifest, but the map notation is how
// anyone actually wants to write "this variable has this value".
func TestKeyValueMapNotationForEnv(t *testing.T) {
	got := parseStandards(t, `
Deployment:
  spec:
    containers:
    - name: app
      env:
        APP_ENV: production
        LOG_DIR:
`)
	// Each key asserts TWO things. The element-exists half is the important one:
	// without it a DELETED env var makes the value path match nothing, which is
	// N/A rather than a failure - so the check would pass silently.
	cases := []struct {
		label string
		cond  Condition
		want  []string
	}{
		{"spec.containers(app).env(APP_ENV)", CondExists, nil},
		{"spec.containers(app).env(APP_ENV).value", CondEqual, []string{"production"}},
		{"spec.containers(app).env(LOG_DIR)", CondExists, nil},
		{"spec.containers(app).env(LOG_DIR).value", CondExists, nil},
	}
	for _, c := range cases {
		e, ok := got[c.label]
		if !ok {
			t.Errorf("no entry generated for %s (got %d entries: %v)", c.label, len(got), keysOf(got))
			continue
		}
		if e.Constraint.Cond != c.cond {
			t.Errorf("%s: condition = %s, want %s", c.label, e.Constraint.Cond, c.cond)
		}
		if c.want != nil && strings.Join(e.Constraint.Operand, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: operand = %v, want %v", c.label, e.Constraint.Operand, c.want)
		}
	}
	if len(got) != 5 { // 4 above + the keyed container element itself
		t.Errorf("generated %d entries, want 5: %v", len(got), keysOf(got))
	}
}

// The notation must be recognised wherever the field appears. `env` lives inside
// a container, which is a LIST ELEMENT - a check that only looked at plain maps
// would miss it entirely and silently build ".env.APP_ENV" instead.
func TestKeyValueNotationInsideListElement(t *testing.T) {
	got := parseStandards(t, `
Deployment:
  spec:
    containers:
    - name: app
      env:
        A: "1"
`)
	if _, ok := got["spec.containers(app).env(A).value"]; !ok {
		t.Errorf("env inside a list element was not recognised: %v", keysOf(got))
	}
}

// Annotations and labels are already maps in the manifest, so the same notation
// is the natural shape - and keys with "." or "/" must be bracket-quoted in the
// generated path or the path parser would split them.
func TestAnnotationKeysAreQuoted(t *testing.T) {
	got := parseStandards(t, `
Deployment:
  metadata:
    annotations:
      prometheus.io/scrape: "true"
      simple:
`)
	var found bool
	for _, e := range got {
		if strings.Contains(e.Path, "['prometheus.io/scrape']") {
			found = true
			if e.Constraint.Cond != CondEqual {
				t.Errorf("annotation with a value should be Equal, got %s", e.Constraint.Cond)
			}
		}
	}
	if !found {
		t.Errorf("a dotted annotation key was not bracket-quoted: %v", pathsOf(got))
	}
	for _, e := range got {
		if strings.HasSuffix(e.Path, ".simple") && e.Constraint.Cond != CondExists {
			t.Errorf("an empty annotation should be Exists, got %s", e.Constraint.Cond)
		}
	}
}

// A field NOT listed as a key/value list keeps the plain map meaning.
func TestNonKeyValueFieldKeepsMapMeaning(t *testing.T) {
	got := parseStandards(t, `
Deployment:
  spec:
    selector:
      app: my-app
`)
	if _, ok := got["spec.selector.app"]; !ok {
		t.Errorf("a plain map field should keep its map path: %v", keysOf(got))
	}
}

func keysOf(m map[string]Entry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func pathsOf(m map[string]Entry) []string {
	out := make([]string, 0, len(m))
	for _, e := range m {
		out = append(out, e.Path)
	}
	return out
}

// Labels get the same treatment as annotations and env: a value means
// exists-and-equals, an empty value means exists-and-non-empty, and keys with
// "." or "/" are bracket-quoted so the path parser does not split them.
func TestLabelKeyValueNotation(t *testing.T) {
	got := parseStandards(t, `
Deployment:
  metadata:
    labels:
      app: my-app
      version:
      app.kubernetes.io/part-of: platform
`)
	byPath := map[string]Entry{}
	for _, e := range got {
		byPath[e.Path] = e
	}

	cases := []struct {
		path string
		cond Condition
		want string
	}{
		{"$.metadata.labels.app", CondEqual, "my-app"},
		{"$.metadata.labels.version", CondExists, ""},
		{"$.metadata.labels['app.kubernetes.io/part-of']", CondEqual, "platform"},
	}
	for _, c := range cases {
		e, ok := byPath[c.path]
		if !ok {
			t.Errorf("no entry for %s (got: %v)", c.path, pathsOf(got))
			continue
		}
		if e.Constraint.Cond != c.cond {
			t.Errorf("%s: condition = %s, want %s", c.path, e.Constraint.Cond, c.cond)
		}
		if c.want != "" && strings.Join(e.Constraint.Operand, ",") != c.want {
			t.Errorf("%s: operand = %v, want %q", c.path, e.Constraint.Operand, c.want)
		}
	}

	// Labels are ALREADY maps in the manifest, so unlike env they must NOT be
	// rewritten into a [?(@.name=='...')] selector.
	for _, e := range got {
		if strings.Contains(e.Path, "labels[?(") {
			t.Errorf("a label was translated as a name/value list: %s", e.Path)
		}
	}
}
