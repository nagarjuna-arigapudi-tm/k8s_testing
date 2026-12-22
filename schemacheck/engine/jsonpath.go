package engine

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// EvalPath evaluates a small JSONPath subset against a decoded manifest node and
// returns every matching leaf, stringified. Empty result with a nil error means
// "the path matched nothing" (a normal outcome, distinct from a malformed path).
//
// Supported syntax:
//
//	$                       root
//	.field                  map key
//	['field'] / ["field"]   map key, bracket form allows dots in the key
//	[*] / .*               every element of a list, or every value of a map
//	[n]                     list element by index
//	[?(@.k=='v')]           list elements whose field k equals v
//	left > right            evaluate left to a YAML string, parse it, then
//	                        evaluate right against the parsed document
//	                        (used to descend into config embedded in a ConfigMap)
func EvalPath(path string, root interface{}) ([]string, error) {
	if gt := topLevelGt(path); gt >= 0 {
		left := strings.TrimSpace(path[:gt])
		right := strings.TrimSpace(path[gt+1:])
		outer, err := EvalPath(left, root)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, s := range outer {
			var sub interface{}
			if err := yaml.Unmarshal([]byte(s), &sub); err != nil {
				return nil, fmt.Errorf("value at %q is not parseable YAML for embedded descent: %w", left, err)
			}
			inner, err := EvalPath(right, sub)
			if err != nil {
				return nil, err
			}
			out = append(out, inner...)
		}
		return out, nil
	}

	segs, err := tokenize(path)
	if err != nil {
		return nil, err
	}
	nodes := []interface{}{normalize(root)}
	for _, seg := range segs {
		nodes = seg.apply(nodes)
	}
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		out = append(out, stringify(n))
	}
	return out, nil
}

// --- segments ---------------------------------------------------------------

type segment interface {
	apply([]interface{}) []interface{}
}

type keySeg struct{ name string }
type wildcardSeg struct{}
type indexSeg struct{ i int }
type filterSeg struct{ field, value string }

func (s keySeg) apply(in []interface{}) []interface{} {
	var out []interface{}
	for _, n := range in {
		if m, ok := asMap(n); ok {
			if v, ok := m[s.name]; ok {
				out = append(out, normalize(v))
			}
		}
	}
	return out
}

// wildcardSeg expands to every element of a list AND every value of a map. The
// map case is what makes `$.service.pipelines.*.processors[0]` work - "the
// first processor of every pipeline", where the pipeline names are not known in
// advance. Map values are visited in sorted key order so the result set is
// stable between runs.
func (wildcardSeg) apply(in []interface{}) []interface{} {
	var out []interface{}
	for _, n := range in {
		switch v := n.(type) {
		case []interface{}:
			for _, e := range v {
				out = append(out, normalize(e))
			}
		case map[string]interface{}:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				out = append(out, normalize(v[k]))
			}
		default:
			if m, ok := asMap(n); ok {
				keys := make([]string, 0, len(m))
				for k := range m {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					out = append(out, normalize(m[k]))
				}
			}
		}
	}
	return out
}

func (s indexSeg) apply(in []interface{}) []interface{} {
	var out []interface{}
	for _, n := range in {
		if l, ok := n.([]interface{}); ok && s.i >= 0 && s.i < len(l) {
			out = append(out, normalize(l[s.i]))
		}
	}
	return out
}

func (s filterSeg) apply(in []interface{}) []interface{} {
	var out []interface{}
	for _, n := range in {
		l, ok := n.([]interface{})
		if !ok {
			continue
		}
		for _, e := range l {
			if m, ok := asMap(e); ok {
				if v, ok := m[s.field]; ok && stringify(normalize(v)) == s.value {
					out = append(out, normalize(e))
				}
			}
		}
	}
	return out
}

// --- tokenizer --------------------------------------------------------------

func tokenize(path string) ([]segment, error) {
	if !strings.HasPrefix(path, "$") {
		return nil, fmt.Errorf("path %q must start with $", path)
	}
	i := 1
	var segs []segment
	for i < len(path) {
		switch path[i] {
		case '.':
			i++
			j := i
			for j < len(path) && path[j] != '.' && path[j] != '[' {
				j++
			}
			if j == i {
				return nil, fmt.Errorf("empty key after '.' in %q", path)
			}
			if path[i:j] == "*" {
				segs = append(segs, wildcardSeg{}) // .* - every map value / list element
			} else {
				segs = append(segs, keySeg{path[i:j]})
			}
			i = j
		case '[':
			close := strings.IndexByte(path[i:], ']')
			if close < 0 {
				return nil, fmt.Errorf("unclosed '[' in %q", path)
			}
			seg, err := parseBracket(path[i+1:i+close], path)
			if err != nil {
				return nil, err
			}
			segs = append(segs, seg)
			i = i + close + 1
		default:
			return nil, fmt.Errorf("unexpected %q in %q", string(path[i]), path)
		}
	}
	return segs, nil
}

func parseBracket(inner, path string) (segment, error) {
	inner = strings.TrimSpace(inner)
	switch {
	case inner == "*":
		return wildcardSeg{}, nil
	case strings.HasPrefix(inner, "?(") && strings.HasSuffix(inner, ")"):
		return parseFilter(inner[2:len(inner)-1], path)
	case len(inner) >= 2 && (inner[0] == '\'' || inner[0] == '"'):
		return keySeg{unquote(inner)}, nil
	default:
		if n, err := strconv.Atoi(inner); err == nil {
			return indexSeg{n}, nil
		}
		return nil, fmt.Errorf("unsupported bracket [%s] in %q", inner, path)
	}
}

func parseFilter(expr, path string) (segment, error) {
	sep := strings.Index(expr, "==")
	if sep < 0 {
		return nil, fmt.Errorf("filter %q in %q must be @.<field>=='<value>'", expr, path)
	}
	lhs := strings.TrimSpace(expr[:sep])
	rhs := strings.TrimSpace(expr[sep+2:])
	field := strings.TrimPrefix(lhs, "@.")
	if strings.HasPrefix(lhs, "@[") {
		field = unquote(strings.TrimSuffix(strings.TrimPrefix(lhs, "@["), "]"))
	}
	if field == "" || field == lhs && !strings.HasPrefix(lhs, "@") {
		return nil, fmt.Errorf("filter %q in %q must reference @.<field>", expr, path)
	}
	return filterSeg{field: field, value: unquote(rhs)}, nil
}

// --- helpers ----------------------------------------------------------------

// topLevelGt returns the index of a '>' that is not inside brackets or quotes,
// or -1. That marks an embedded-descent boundary.
func topLevelGt(path string) int {
	depth, inQuote := 0, byte(0)
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch {
		case inQuote != 0:
			if c == inQuote {
				inQuote = 0
			}
		case c == '\'' || c == '"':
			inQuote = c
		case c == '[':
			depth++
		case c == ']':
			depth--
		case c == '>' && depth == 0:
			return i
		}
	}
	return -1
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// asMap accepts both string-keyed and interface-keyed maps that YAML may produce.
func asMap(n interface{}) (map[string]interface{}, bool) {
	switch m := n.(type) {
	case map[string]interface{}:
		return m, true
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(m))
		for k, v := range m {
			out[fmt.Sprintf("%v", k)] = v
		}
		return out, true
	default:
		return nil, false
	}
}

// normalize converts interface-keyed maps (yaml.v3 can emit them) into
// string-keyed maps recursively, so the rest of the evaluator sees one shape.
func normalize(n interface{}) interface{} {
	switch v := n.(type) {
	case map[interface{}]interface{}:
		m, _ := asMap(v)
		return m
	default:
		return n
	}
}

func stringify(n interface{}) string {
	switch v := n.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", v)
	}
}
