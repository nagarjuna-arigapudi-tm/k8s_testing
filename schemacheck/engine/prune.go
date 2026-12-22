package engine

import (
	"fmt"
	"strings"
)

// Element-level exclusion
// =======================
//
// A resource-level exclusion skips a whole manifest. An element-level exclusion
// removes specific ELEMENTS of a list inside the manifest (a sidecar container,
// a particular port) so the rest of the resource is still checked.
//
// It is written as a path that traverses a list plus the value that identifies
// the element:
//
//	guardrailsExclude:
//	  Deployment:
//	    - path: $.spec.template.spec.containers[*].name
//	      value: istio-proxy
//
// reads "in Deployments, exclude the container named istio-proxy". The path is
// split at its LAST [*]: everything before is the list, everything after is the
// field within each element that identifies it.
//
// Pruning is done on a DEEP COPY of the manifest - the shared render is never
// mutated - and the constraint is then evaluated against the pruned copy.

// pruneElements returns a copy of body with the elements selected by ex removed.
// If ex is not a valid element exclusion it returns body unchanged.
func pruneElements(body map[string]interface{}, ex Exclusion) map[string]interface{} {
	star := strings.LastIndex(ex.Path, "[*]")
	if star < 0 {
		return body
	}
	listPath := ex.Path[:star]            // e.g. $.spec.template.spec.containers
	fieldSub := ex.Path[star+len("[*]"):] // e.g. .name
	if fieldSub == "" {
		return body
	}
	segs, err := tokenize(normalizePath(listPath))
	if err != nil {
		return body
	}
	drop, err := ex.matcher()
	if err != nil {
		return body // surfaced by Config.Validate
	}
	pruneList(body, segs, "$"+fieldSub, drop)
	return body
}

// pruneList walks segs to each target list and drops elements whose identifier
// field satisfies drop. It mutates the (already copied) tree in place.
func pruneList(node interface{}, segs []segment, fieldPath string, drop func(string) bool) interface{} {
	node = normalize(node)
	if len(segs) == 0 {
		list, ok := node.([]interface{})
		if !ok {
			return node
		}
		kept := make([]interface{}, 0, len(list))
		for _, e := range list {
			vals, err := EvalPath(fieldPath, e)
			if err == nil && anyMatch(vals, drop) {
				continue // drop this element
			}
			kept = append(kept, e)
		}
		return kept
	}

	rest := segs[1:]
	switch s := segs[0].(type) {
	case keySeg:
		if m, ok := asMap(node); ok {
			if v, ok := m[s.name]; ok {
				m[s.name] = pruneList(v, rest, fieldPath, drop)
			}
			return m
		}
	case wildcardSeg:
		if list, ok := node.([]interface{}); ok {
			for i, e := range list {
				list[i] = pruneList(e, rest, fieldPath, drop)
			}
			return list
		}
	case indexSeg:
		if list, ok := node.([]interface{}); ok && s.i >= 0 && s.i < len(list) {
			list[s.i] = pruneList(list[s.i], rest, fieldPath, drop)
			return list
		}
	case filterSeg:
		if list, ok := node.([]interface{}); ok {
			for i, e := range list {
				if m, ok := asMap(e); ok {
					if v, ok := m[s.field]; ok && stringify(normalize(v)) == s.value {
						list[i] = pruneList(e, rest, fieldPath, drop)
					}
				}
			}
			return list
		}
	}
	return node
}

func anyMatch(vals []string, pred func(string) bool) bool {
	for _, v := range vals {
		if pred(v) {
			return true
		}
	}
	return false
}

// deepCopyBody returns a fully independent copy of a manifest body so pruning
// never touches the shared render.
func deepCopyBody(body map[string]interface{}) map[string]interface{} {
	c, _ := deepCopy(body).(map[string]interface{})
	return c
}

func deepCopy(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		m := make(map[string]interface{}, len(x))
		for k, val := range x {
			m[k] = deepCopy(val)
		}
		return m
	case map[interface{}]interface{}:
		m := make(map[string]interface{}, len(x))
		for k, val := range x {
			m[fmt.Sprintf("%v", k)] = deepCopy(val)
		}
		return m
	case []interface{}:
		l := make([]interface{}, len(x))
		for i, val := range x {
			l[i] = deepCopy(val)
		}
		return l
	default:
		return v // scalars are immutable
	}
}
