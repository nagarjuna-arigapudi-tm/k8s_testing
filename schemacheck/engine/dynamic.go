package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A dynamic test is generated from one leaf of a standards or guardrails file.
// Unlike an explicit test (which unions values across resources on purpose, to
// compare sets), a dynamic test checks EVERY manifest of the kind INDEPENDENTLY,
// so a single non-compliant resource is named even when its siblings comply.

// Dynamic-test naming convention
// ================================
//
// Every generated test has a stable, unique, human-readable name:
//
//	<source>/<Kind>/<path-label>
//
//	source      "standard" or "guardrail" - which file the leaf came from
//	Kind        the Kubernetes kind (Deployment, Service, ...)
//	path-label  the element path, compacted for readability and for `go test
//	            -run` / config `disabled:`
//
// The path is compacted deterministically:
//
//	$.                       dropped
//	['key']                  -> .key
//	[?(@.name=='X')]         -> (X)          keyed list element
//	[*]                      -> []           every list element
//	/  and spaces            -> _            (so labels stay one -run segment)
//
// Examples:
//
//	guardrail/Deployment/spec.replicas
//	guardrail/Deployment/spec.template.spec.containers(my-app).resources.requests.memory
//	standard/Deployment/spec.template.spec.containers[].ports[].name
//	standard/Deployment/spec.template.spec.containers(my-app).env(APP_ENV).value
//
// The name is derived purely from (source, kind, path), so it is stable across
// runs and lets you disable a generated test by name in config.yaml.
var (
	reBracketKey = regexp.MustCompile(`\['([^']*)'\]`)
	reNameSel    = regexp.MustCompile(`\[\?\(@\.name==['"]([^'"]*)['"]\)\]`)
)

// PathLabel compacts a JSONPath into the label used in a dynamic test name.
func PathLabel(path string) string {
	s := strings.TrimPrefix(path, "$.")
	s = strings.TrimPrefix(s, "$")
	s = reNameSel.ReplaceAllString(s, "($1)")
	s = reBracketKey.ReplaceAllString(s, ".$1")
	s = strings.ReplaceAll(s, "[*]", "[]")
	s = strings.NewReplacer("/", "_", " ", "_").Replace(s)
	return strings.Trim(s, ".")
}

// DynamicName is the full stable name of a generated test.
func DynamicName(source string, e Entry) string {
	return fmt.Sprintf("%s/%s/%s", source, e.Kind, PathLabel(e.Path))
}

// DynamicLabel is the per-entry subtest label (the parent t.Run already carries
// the source): "<Kind>/<path-label>".
func DynamicLabel(e Entry) string {
	return e.Kind + "/" + PathLabel(e.Path)
}

// RunConstraintEntry checks that every applicable manifest of e.Kind complies
// with the constraint at e.Path. Rules:
//
//   - no manifests of the kind        -> skip (nothing to govern)
//   - a manifest excluded by config   -> not checked
//   - the path is absent on a manifest and the constraint is not Exists/Absent
//     -> that manifest is N/A (the field simply is not there); use an Exists
//     leaf to REQUIRE presence
//   - any remaining manifest that violates the constraint -> failure, naming it
func RunConstraintEntry(source string, e Entry, extract Extract, m Manifests, cfg *Config) Result {
	name := DynamicName(source, e)
	var au *AuditEntry
	if AuditEnabled() {
		au = newAudit(name, fmt.Sprintf("%s %s", e.Constraint.Cond, e.Constraint.Raw), source)
		au.whereFirst(e.Kind + ":" + e.Path)
	}
	res := runConstraintEntry(source, e, extract, m, cfg, au)
	au.submit(res)
	return res
}

func runConstraintEntry(source string, e Entry, extract Extract, m Manifests, cfg *Config, au *AuditEntry) Result {
	name := DynamicName(source, e)

	var ofKind []Doc
	for _, d := range m {
		if d.Kind == e.Kind {
			ofKind = append(ofKind, d)
		}
	}
	if len(ofKind) == 0 {
		return skip(name, fmt.Sprintf("no %s manifests rendered", e.Kind))
	}

	requiresValue := e.Constraint.Cond != CondExists && e.Constraint.Cond != CondAbsent
	elementExcls := cfg.ElementExclusions(source, e.Kind)
	var violations []string
	// what each manifest actually had at this path, for the audit trail
	var seen []string
	evaluated := 0
	for _, d := range ofKind {
		if cfg.ResourceExcluded(source, e.Kind, d) {
			continue
		}
		body := d.Body
		if len(elementExcls) > 0 {
			body = deepCopyBody(d.Body)
			for _, ex := range elementExcls {
				body = pruneElements(body, ex)
			}
		}
		vals, err := EvalPath(e.Path, body)
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: path error: %v", d.Name, err))
			continue
		}
		vals = applyExtract(extract, vals)
		if len(vals) == 0 && requiresValue {
			continue // field absent here; this constraint does not apply
		}
		evaluated++
		seen = append(seen, fmt.Sprintf("%s=%s", d.Name, joinSet(vals)))
		if msg := evalCondition(e.Constraint.Cond, vals, e.Constraint.Operand); msg != "" {
			violations = append(violations, fmt.Sprintf("%s: %s (found %s)", d.Name, msg, joinSet(vals)))
		}
	}
	// A dynamic test checks every manifest of the kind, so the trail records
	// one value set per manifest rather than a single set.
	sort.Strings(seen)
	au.first(e.Kind+":"+e.Path, seen)
	au.second("constraint", e.Constraint.Operand)

	if len(violations) > 0 {
		sort.Strings(violations)
		return fail(name, fmt.Sprintf("requires %s %s\n    %s",
			e.Constraint.Cond, e.Constraint.Raw, strings.Join(violations, "\n    ")))
	}
	if evaluated == 0 {
		return skip(name, fmt.Sprintf("no applicable %s manifests (excluded or field absent)", e.Kind))
	}
	return pass(name)
}
