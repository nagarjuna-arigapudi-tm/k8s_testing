package engine

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"text/template"

	yaml "gopkg.in/yaml.v3"
)

// A constraint file (defaults.yaml, standards.yaml, guardrails.yaml) is written
// in the SHAPE of the manifests it describes. The top level is keyed by kind;
// under it the structure mirrors the object, and each leaf is a requirement:
//
//	Deployment:
//	  spec:
//	    replicas: [3-5]                 # numeric range
//	    template:
//	      metadata:
//	        labels:
//	          app:                      # (empty) -> must exist
//	        annotations:
//	          prometheus.io/scrape: "true"   # must equal "true"
//	      spec:
//	        containers:
//	        - name: "{{ .Release.Name }}"    # template, then equal
//	          ports:
//	          - name: ["http", "https"]      # one-of
//	            containerPort: [4000-7000]   # numeric range
//	          resources:
//	            requests:
//	              memory: {lt: "64Mi"}       # quantity less-than
//	          securityContext:
//	            allowPrivilegeEscalation: false   # equal
//
// Leaf grammar (all valid YAML):
//
//	scalar            equal            e.g. false, "128Mi", 1000
//	{{ ... }}         template, equal  rendered with {{ .Release.Name }} etc.
//	(empty / null)    exists
//	[a, b, c]         one-of           actual value must be one of these
//	[LO-HI]           range            single element "LO-HI" of digits
//	{lt: X}           less-than        also gt / lte / gte (quantities)
//	{range: [LO,HI]}  range
//	{oneof: [...]}    one-of
//	{regex: "..."}    regex
//	{exists: true}    exists
//
// A list of MAPS (containers, ports) is a descent: its path gets "[*]" and the
// first element is treated as the requirement for every element.

// Entry is one flattened leaf: the path within a manifest kind and what must
// hold there.
type Entry struct {
	Kind       string
	Path       string
	Constraint Constraint
}

// Constraint is a leaf requirement, already mapped onto the comparison engine.
type Constraint struct {
	Cond    Condition
	Operand []string // meaning depends on Cond (see schema.go)
	Raw     string   // original leaf text, for diagnostics
}

var (
	opKeys    = map[string]Condition{"lt": CondLessThan, "lte": CondLessOrEqual, "gt": CondGreaterThan, "gte": CondGreaterOrEqual, "range": CondRange, "oneof": CondSubset, "regex": CondRegEX, "equal": CondEqual, "exists": CondExists}
	rangeText = regexp.MustCompile(`^\s*(-?\d+(?:\.\d+)?)\s*-\s*(-?\d+(?:\.\d+)?)\s*$`)
)

// ParseConstraintFile reads a manifest-shaped constraint file and flattens it
// into entries. tmplCtx is the value passed to any {{ ... }} leaf (so authors
// can write {{ .Release.Name }}). A missing file yields no entries, not an error.
// DefaultKeyValueLists are the manifest fields that are LISTS of {name, value}
// objects. Declared as data (config.yaml `keyValueLists:`) with this as the
// fallback, because `env` is universal enough to be worth working out of the box
// while anything chart-specific stays out of Go.
var DefaultKeyValueLists = []string{"env"}

// ParseConstraintFile parses a standards/guardrails file into entries.
// kvLists names the fields that are name/value lists; nil means
// DefaultKeyValueLists.
func ParseConstraintFile(path string, tmplCtx interface{}, kvLists []string) ([]Entry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var top map[string]interface{}
	if err := yaml.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return parseConstraintTop(top, tmplCtx, kvLists, path)
}

// ParseConstraintTree is ParseConstraintFile over an already-parsed tree - used
// for the `defaults:` block inside config.yaml.
func ParseConstraintTree(top map[string]interface{}, tmplCtx interface{}, kvLists []string) ([]Entry, error) {
	return parseConstraintTop(top, tmplCtx, kvLists, "config.yaml defaults")
}

func parseConstraintTop(top map[string]interface{}, tmplCtx interface{}, kvLists []string, path string) ([]Entry, error) {
	var entries []Entry
	kinds := make([]string, 0, len(top))
	for k := range top {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	if kvLists == nil {
		kvLists = DefaultKeyValueLists
	}
	kv := make(map[string]bool, len(kvLists))
	for _, k := range kvLists {
		kv[k] = true
	}
	for _, kind := range kinds {
		if kind == RelationsKey {
			continue // reserved: cross-over checks, not a manifest kind
		}
		w := &walker{kind: kind, ctx: tmplCtx, file: path, kvLists: kv}
		if err := w.walk("$", top[kind]); err != nil {
			return nil, err
		}
		entries = append(entries, w.out...)
	}
	return entries, nil
}

type walker struct {
	kind    string
	ctx     interface{}
	file    string
	out     []Entry
	kvLists map[string]bool // fields that are name/value lists - see walkKeyValueMap
}

func (w *walker) add(path string, c Constraint) {
	w.out = append(w.out, Entry{Kind: w.kind, Path: path, Constraint: c})
}

func (w *walker) walk(path string, node interface{}) error {
	node = normalize(node)
	switch v := node.(type) {
	case nil:
		w.add(path, Constraint{Cond: CondExists, Raw: "(exists)"})
		return nil
	case map[string]interface{}:
		if c, ok, err := w.opMap(v); err != nil {
			return err
		} else if ok {
			w.add(path, c)
			return nil
		}
		return w.walkMap(path, v)
	case []interface{}:
		return w.walkSeq(path, v)
	default: // scalar
		c, err := w.scalar(path, stringify(v))
		if err != nil {
			return err
		}
		w.add(path, c)
		return nil
	}
}

func (w *walker) walkMap(path string, m map[string]interface{}) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := w.walkKey(path, k, m[k]); err != nil {
			return err
		}
	}
	return nil
}

// walkKey descends into one named field. EVERY descent goes through here so the
// key/value-map notation is recognised wherever the field appears - `env` lives
// inside a container, which is a list element, so a check in walkMap alone would
// never have seen it.
func (w *walker) walkKey(base, key string, node interface{}) error {
	if w.kvLists[key] {
		if inner, ok := asMap(node); ok {
			return w.walkKeyValueMap(joinPath(base, key), inner)
		}
	}
	return w.walk(joinPath(base, key), node)
}

// walkKeyValueMap handles the map notation for a field that is really a list of
// {name, value} objects:
//
//	env:
//	  APP_ENV: production   # must exist AND equal "production"
//	  LOG_DIR:              # must exist AND be non-empty
//
// which is the same thing as the manifest-shaped list form, but readable when
// all you are stating is "this key has this value":
//
//	env:
//	  - name: APP_ENV
//	    value: production
//
// Each key produces TWO entries, exactly as the list form does:
//
//  1. the ELEMENT must exist. Without it, a missing env var would make the
//     value path match nothing, which is treated as N/A rather than a failure -
//     so a deleted env var would pass silently. That is the failure mode this
//     whole suite exists to prevent.
//  2. its `value`. A scalar means equals; an EMPTY value means Exists, which
//     also rejects present-but-empty - "it must have a real value".
func (w *walker) walkKeyValueMap(path string, m map[string]interface{}) error {
	for _, k := range sortedKeys(m) {
		key, err := w.render(k)
		if err != nil {
			return err
		}
		sel := fmt.Sprintf("%s[?(@.name=='%s')]", path, key)
		w.add(sel, Constraint{Cond: CondExists, Raw: fmt.Sprintf("element name=%s present", key)})

		valuePath := joinPath(sel, "value")
		if m[k] == nil {
			w.add(valuePath, Constraint{Cond: CondExists, Raw: "(non-empty)"})
			continue
		}
		if err := w.walk(valuePath, m[k]); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) walkSeq(path string, seq []interface{}) error {
	if len(seq) == 0 {
		w.add(path, Constraint{Cond: CondExists, Raw: "(exists)"})
		return nil
	}
	// A sequence of maps is a list of objects (containers, ports, env). A
	// sequence of scalars is a leaf: one-of, or range for a single "LO-HI".
	if elem, isMap := asMap(seq[0]); isMap {
		return w.walkListOfMaps(path, elem)
	}
	strs := make([]string, len(seq))
	for i, e := range seq {
		strs[i] = stringify(normalize(e))
	}
	if len(strs) == 1 {
		if m := rangeText.FindStringSubmatch(strs[0]); m != nil {
			w.add(path, Constraint{Cond: CondRange, Operand: []string{m[1], m[2]}, Raw: strs[0]})
			return nil
		}
	}
	w.add(path, Constraint{Cond: CondSubset, Operand: strs, Raw: fmt.Sprintf("one-of %v", strs)})
	return nil
}

// walkListOfMaps handles a list of objects two ways:
//
//   - KEYED: the element has a `name` whose value is a plain scalar (e.g. an env
//     var name, or a specific port/container name). The name becomes a selector
//     [?(@.name=='X')]; the element must EXIST, and each other field is a
//     constraint at that selected element. This is how env vars work: name
//     alone -> "key present"; name + value -> "key present with that value".
//
//   - UNION: otherwise (no name, or name is itself a set/range constraint). The
//     path gets [*] and each field is asserted across ALL elements - e.g. every
//     container port's name must be one-of {http, https}.
func (w *walker) walkListOfMaps(path string, elem map[string]interface{}) error {
	nameVal, hasName := elem["name"]
	if hasName && isPlainScalar(nameVal) {
		key, err := w.render(stringify(normalize(nameVal)))
		if err != nil {
			return err
		}
		sel := fmt.Sprintf("%s[?(@.name=='%s')]", path, key)
		w.add(sel, Constraint{Cond: CondExists, Raw: fmt.Sprintf("element name=%s present", key)})
		for _, k := range sortedKeys(elem) {
			if k == "name" {
				continue
			}
			if err := w.walkKey(sel, k, elem[k]); err != nil {
				return err
			}
		}
		return nil
	}
	return w.walk(path+"[*]", elem)
}

// opMap recognizes a single-key operator map like {lt: "64Mi"}.
func (w *walker) opMap(m map[string]interface{}) (Constraint, bool, error) {
	if len(m) != 1 {
		return Constraint{}, false, nil
	}
	for k, v := range m {
		cond, ok := opKeys[strings.ToLower(k)]
		if !ok {
			return Constraint{}, false, nil
		}
		switch cond {
		case CondExists:
			return Constraint{Cond: CondExists, Raw: "{exists}"}, true, nil
		case CondRange, CondSubset:
			return Constraint{Cond: cond, Operand: coerceList(v), Raw: fmt.Sprintf("{%s: %v}", k, v)}, true, nil
		default: // lt/lte/gt/gte/regex/equal - single operand
			s, err := w.render(stringify(normalize(v)))
			if err != nil {
				return Constraint{}, false, err
			}
			return Constraint{Cond: cond, Operand: []string{s}, Raw: fmt.Sprintf("{%s: %v}", k, v)}, true, nil
		}
	}
	return Constraint{}, false, nil
}

// scalar classifies a bare scalar leaf:
//
//	"LO-HI"        range
//	"a,b,c"        one-of (comma-separated list; actual must be one of these)
//	{{ ... }}      rendered, then equal
//	anything else  equal
func (w *walker) scalar(path, s string) (Constraint, error) {
	rendered, err := w.render(s)
	if err != nil {
		return Constraint{}, err
	}
	if m := rangeText.FindStringSubmatch(rendered); m != nil {
		return Constraint{Cond: CondRange, Operand: []string{m[1], m[2]}, Raw: s}, nil
	}
	if strings.Contains(rendered, ",") {
		return Constraint{Cond: CondSubset, Operand: splitTrim(rendered, ","), Raw: s}, nil
	}
	return Constraint{Cond: CondEqual, Operand: []string{rendered}, Raw: s}, nil
}

// isPlainScalar reports whether a value is a single scalar that names a specific
// element (so a keyed list selector can be built) - as opposed to a set/range,
// which is a constraint on the field rather than a key.
func isPlainScalar(v interface{}) bool {
	switch s := normalize(v).(type) {
	case string:
		return !strings.Contains(s, ",") && rangeText.FindStringSubmatch(s) == nil
	case nil:
		return false
	case []interface{}, map[string]interface{}:
		return false
	default:
		return true // numbers, bools
	}
}

func sortedKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func splitTrim(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (w *walker) render(s string) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	tmpl, err := template.New("leaf").Option("missingkey=error").Parse(s)
	if err != nil {
		return "", fmt.Errorf("%s: template %q: %w", w.file, s, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, w.ctx); err != nil {
		return "", fmt.Errorf("%s: rendering %q: %w", w.file, s, err)
	}
	return buf.String(), nil
}

// joinPath appends a key, using bracket form when the key contains characters
// that dot-notation cannot carry (dots, slashes) - e.g. prometheus.io/scrape.
func joinPath(base, key string) string {
	if strings.ContainsAny(key, "./") {
		return base + "['" + key + "']"
	}
	return base + "." + key
}

// TemplateContext mirrors the small slice of Helm's context the constraint
// files may reference: {{ .Release.Name }}.
func TemplateContext(rc RenderConfig) map[string]interface{} {
	return map[string]interface{}{
		"Release": map[string]interface{}{"Name": rc.ReleaseName},
	}
}
