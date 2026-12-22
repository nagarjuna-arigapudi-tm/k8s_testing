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
	Skipped bool
	Message string
}

// RunTest evaluates a single explicit test against the rendered manifests. The
// test must already be RESOLVED (Suite.Resolve): aliases pinned, path
// parameters expanded, baseline values looked up. It never panics on missing
// data: a path that matches nothing yields an empty set, and an alias that
// matches no rendered object yields a clear failure.
func RunTest(t Test, m Manifests) Result {
	// Built only when auditing is on; a nil entry makes every record call below
	// a no-op, so an audit-off run pays nothing.
	var au *AuditEntry
	if AuditEnabled() {
		au = newAudit(t.Name, string(t.Condition), string(t.Type))
	}
	res := runTest(t, m, au)
	au.submit(res)
	return res
}

// runTest is RunTest's body. It records what it looked at in au as it goes, so
// the audit trail is written once, by RunTest, no matter which branch returned.
func runTest(t Test, m Manifests, au *AuditEntry) Result {
	// First parameter always comes from the chart.
	au.whereFirst(describeElement(t.First))
	first, err := resolveChart(t.First, m)
	if err != nil {
		au.note("first element could not be resolved")
		if t.AllowsMissing() {
			return skip(t.Name, fmt.Sprintf("first is optional and absent: %v", err))
		}
		return fail(t.Name, fmt.Sprintf("first: %v", err))
	}
	// A path that resolves to an empty set never ran its assertion. Treating
	// that as a pass is the failure mode this suite exists to avoid, so it is a
	// failure unless the test opts out or the condition is about absence.
	if len(first) == 0 && t.Condition != CondAbsent && t.Condition != CondExists {
		if t.AllowsMissing() {
			return skip(t.Name, fmt.Sprintf("first %s matched nothing and allowMissing is set", t.First.Path))
		}
		return fail(t.Name, fmt.Sprintf(
			"first %s on %s matched nothing, so the assertion never ran",
			t.First.Path, describeManifest(t.First)))
	}

	au.first(describeElement(t.First), first)

	// Exists / Absent / Unique are properties of the first parameter alone.
	if t.Condition == CondExists || t.Condition == CondAbsent || t.Condition == CondUnique {
		return verdict(t.Name, evalCondition(t.Condition, first, nil))
	}

	var second []string
	switch t.Type {
	case KindValue:
		// A value test's expectation was resolved out of BaseLineValues by
		// Suite.Resolve. Validation rejects a value test without one, so an
		// empty set here means the suite was built by something that skipped
		// resolution - fail rather than compare against nothing, which Subset
		// would call a pass.
		if len(t.SecondValues) == 0 {
			return fail(t.Name, "second has no baseline values to compare against (was the suite resolved?)")
		}
		second = t.SecondValues
		au.second("baseline."+t.Second.Baseline, second)
	case KindCross:
		au.whereSecond(describeElement(*t.Second.Element))
		vals, err := resolveChart(*t.Second.Element, m)
		if err != nil {
			au.note("second element could not be resolved")
			return fail(t.Name, fmt.Sprintf("second: %v", err))
		}
		second = vals
		au.second(describeElement(*t.Second.Element), second)
	default:
		return fail(t.Name, fmt.Sprintf("unknown type %q", t.Type))
	}

	if msg := evalCondition(t.Condition, first, second); msg != "" {
		return fail(t.Name, fmt.Sprintf("%s\n    first  %s %s -> %s\n    second %s -> %s",
			msg, describeManifest(t.First), t.First.Path, joinSet(first),
			describeSecond(t), joinSet(second)))
	}
	return pass(t.Name)
}

// resolveChart selects the aliased manifest and gathers the element's values.
// The alias pins kind AND name, so exactly the declared object is read - two
// objects of the same kind never blur together.
func resolveChart(e Element, m Manifests) ([]string, error) {
	docs, err := m.Select(e.Kind, "name="+e.Name)
	if err != nil {
		return nil, fmt.Errorf("manifest %s: %w", describeManifest(e), err)
	}
	var vals []string
	for _, d := range docs {
		got, err := EvalPath(e.Path, d.Body)
		if err != nil {
			return nil, fmt.Errorf("path %q on %s/%s: %w", e.Path, d.Kind, d.Name, err)
		}
		vals = append(vals, got...)
	}
	return applyExtract(e.Extract, vals), nil
}

// describeManifest names an element's target: alias(Kind/name).
func describeManifest(e Element) string {
	if e.Kind == "" {
		return e.Manifest
	}
	return fmt.Sprintf("%s(%s/%s)", e.Manifest, e.Kind, e.Name)
}

func describeSecond(t Test) string {
	if t.Type == KindValue {
		return "baseline." + t.Second.Baseline
	}
	return fmt.Sprintf("%s %s", describeManifest(*t.Second.Element), t.Second.Element.Path)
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
