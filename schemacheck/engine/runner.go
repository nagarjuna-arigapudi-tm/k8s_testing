package engine

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Result is the outcome of running one test.
type Result struct {
	Name    string
	Passed  bool
	Skipped bool // e.g. standard not defined and the test permits it
	Message string
}

// RunTest evaluates a single explicit test against the rendered manifests and
// defaults. It never panics on missing data: a path that matches nothing yields
// an empty set, and a kind/filter that matches no resource yields a clear
// failure.
func RunTest(t Test, m Manifests) Result {
	// Built only when auditing is on; a nil entry makes every record call below
	// a no-op, so an audit-off run pays nothing.
	var au *AuditEntry
	if AuditEnabled() {
		au = newAudit(t.Name, string(t.Condition), string(t.Kind))
	}
	res := runTest(t, m, au)
	au.submit(res)
	return res
}

// runTest is RunTest's body. It records what it looked at in tr as it goes, so
// the audit trail is written once, by RunTest, no matter which branch returned.
func runTest(t Test, m Manifests, au *AuditEntry) Result {
	// First element always comes from the chart.
	au.whereFirst(describeElement(t.FirstElement))
	first, err := resolveChart(t.FirstElement, m)
	if err != nil {
		au.note("first element could not be resolved")
		// Exists/Absent still get to render their verdict against an empty set
		// when the miss is "path matched nothing"; a missing manifest is a hard
		// failure regardless.
		if t.AllowsMissing() {
			return skip(t.Name, fmt.Sprintf("firstElement is optional and absent: %v", err))
		}
		return fail(t.Name, fmt.Sprintf("firstElement: %v", err))
	}
	// A path that resolves to an empty set never ran its assertion. Treating
	// that as a pass is the failure mode this suite exists to avoid, so it is a
	// failure unless the test opts out or the condition is about absence.
	if len(first) == 0 && t.Condition != CondAbsent && t.Condition != CondExists {
		if t.AllowsMissing() {
			return skip(t.Name, fmt.Sprintf("firstElement %s matched nothing and allowMissing is set", t.FirstElement.JSONPath))
		}
		return fail(t.Name, fmt.Sprintf(
			"firstElement %s on %s matched nothing, so the assertion never ran",
			t.FirstElement.JSONPath, t.FirstElement.ManifestKind))
	}

	au.first(describeElement(t.FirstElement), first)

	// Exists / Absent are properties of the first element alone.
	if t.Condition == CondExists || t.Condition == CondAbsent {
		return verdict(t.Name, evalCondition(t.Condition, first, nil))
	}

	// Unique is a property of the first set alone, like Exists/Absent.
	if t.Condition == CondUnique {
		return verdict(t.Name, evalCondition(t.Condition, first, nil))
	}

	var second []string
	switch t.Kind {
	case KindValue:
		// A value check states its expectation inline, on the second element.
		// Validation rejects a value check without one, so an empty set here
		// means the suite was built by something that skipped validation - fail
		// rather than compare against nothing, which Subset would call a pass.
		if len(t.SecondElement.Values) == 0 {
			return fail(t.Name, "secondElement has no values: to compare against")
		}
		second = t.SecondElement.Values
		au.second("expected (inline)", second)
	case KindCross:
		au.whereSecond(describeElement(t.SecondElement))
		vals, err := resolveChart(t.SecondElement, m)
		if err != nil {
			au.note("second element could not be resolved")
			return fail(t.Name, fmt.Sprintf("secondElement: %v", err))
		}
		second = vals
		au.second(describeElement(t.SecondElement), second)
	default:
		return fail(t.Name, fmt.Sprintf("unknown kind %q", t.Kind))
	}

	if msg := evalCondition(t.Condition, first, second); msg != "" {
		return fail(t.Name, fmt.Sprintf("%s\n    first  %s %s -> %s\n    second %s -> %s",
			msg, t.FirstElement.ManifestKind, t.FirstElement.JSONPath, joinSet(first),
			describeSecond(t), joinSet(second)))
	}
	return pass(t.Name)
}

// resolveChart selects the matching resources and gathers the element's values
// from each, unioned.
//
// An element names ONE kind. A check that must cover several kinds is expanded
// once per kind before it ever reaches here, so each copy carries that kind's
// own paths and reports its own verdict - see LoadSuiteWithContext.
func resolveChart(e Element, m Manifests) ([]string, error) {
	docs, err := m.Select(e.ManifestKind, e.Filter)
	if err != nil {
		return nil, err
	}
	var vals []string
	for _, d := range docs {
		got, err := EvalPath(e.JSONPath, d.Body)
		if err != nil {
			return nil, fmt.Errorf("path %q on %s/%s: %w", e.JSONPath, d.Kind, d.Name, err)
		}
		vals = append(vals, got...)
	}
	return applyExtract(e.Extract, vals), nil
}

func describeSecond(t Test) string {
	if t.Kind == KindValue {
		return "expected"
	}
	return fmt.Sprintf("%s %s", t.SecondElement.ManifestKind, t.SecondElement.JSONPath)
}

func applyExtract(e Extract, vals []string) []string {
	if e == ExtractNone {
		return vals
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		switch e {
		case ExtractPortFromEndpoint:
			out[i] = v[strings.LastIndex(v, ":")+1:]
		case ExtractImageTag:
			if idx := strings.LastIndex(v, ":"); idx >= 0 {
				out[i] = v[idx+1:]
			} else {
				out[i] = ""
			}
		case ExtractDirname:
			out[i] = filepath.Dir(v)
		default:
			out[i] = v
		}
	}
	return out
}

// --- Result constructors ---

func pass(name string) Result { return Result{Name: name, Passed: true} }
func fail(name, msg string) Result {
	return Result{Name: name, Passed: false, Message: msg}
}
func skip(name, msg string) Result {
	return Result{Name: name, Skipped: true, Passed: true, Message: msg}
}
func verdict(name, msg string) Result {
	if msg == "" {
		return pass(name)
	}
	return fail(name, msg)
}

// Skip builds a skipped Result. Exported because the kit's runner records
// skips (disabled, wrong platform) in its summary from outside this package.
func Skip(name, msg string) Result { return skip(name, msg) }

// Fail builds a failed Result, for a caller outside this package that needs to
// report a problem in the same shape as a check verdict (a render that could
// not be produced, say).
func Fail(name, msg string) Result { return fail(name, msg) }
