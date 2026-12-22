package engine

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// The audit trail.
// ================
//
// Turned on with `audit: true` in config.yaml - a toggle, not a log level. It is
// deliberately independent of logLevel: "record what every check compared" is
// not a verbosity setting, and tying it to one would force a choice between
// having an audit trail and having quiet logs.
//
// Each check produces ONE audit string, built as the check runs and handed over
// whole when the check finishes:
//
//	check      the test name
//	condition  how the two sides had to relate
//	first      the location asked for, and the values found there
//	second     the other side - another location, a defaults lookup, or a
//	           literal expectation - and its values
//	result     PASS / FAIL / SKIP, with the reason when it is not a pass
//
// WHY ONE STRING PER CHECK, WRITTEN AT THE END:
//
// Checks run as parallel subtests. If each one wrote its lines as it went, the
// file would be a shuffle of half-records from a dozen checks and no line would
// mean anything on its own. Building the whole record first and submitting it in
// one piece makes each record contiguous no matter what else is running.
//
// The entries are then sorted by name and written when the run finishes, so the
// FILE is deterministic too: the same chart and the same checks produce the same
// audit document every time, and two runs can be diffed directly. Parallelism
// changes the order things complete in; it no longer changes the artefact.

// AuditEntry is one check's audit string, before rendering.
type AuditEntry struct {
	Name      string
	Kind      string // cross | value | standard | guardrail
	Condition string

	FirstWhere   string
	FirstValues  []string
	FirstKnown   bool
	SecondWhere  string
	SecondValues []string
	SecondKnown  bool

	Result string // PASS | FAIL | SKIP
	Reason string
	Note   string
	// Render is set only when this check rendered the chart with inputs that
	// differ from the suite-wide render shown in the header.
	Render string
	// Extra carries per-check detail lines - for a relation, WHICH manifest
	// contributed which values, so the trail shows the list of Routes and not
	// only the set they add up to.
	Extra []string
}

// String renders the entry as the block that appears in the audit file.
func (e AuditEntry) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "check=%s kind=%s condition=%s result=%s",
		e.Name, orNone(e.Kind), orNone(e.Condition), e.Result)
	if e.FirstKnown {
		fmt.Fprintf(&b, "\n    first  %s -> %s", e.FirstWhere, joinSet(e.FirstValues))
	} else if e.FirstWhere != "" {
		fmt.Fprintf(&b, "\n    first  %s -> (not resolved)", e.FirstWhere)
	}
	if e.SecondKnown {
		fmt.Fprintf(&b, "\n    second %s -> %s", e.SecondWhere, joinSet(e.SecondValues))
	} else if e.SecondWhere != "" {
		fmt.Fprintf(&b, "\n    second %s -> (not resolved)", e.SecondWhere)
	}
	if e.Render != "" {
		fmt.Fprintf(&b, "\n    render %s", strings.ReplaceAll(e.Render, "\n", "\n           "))
	}
	for i, x := range e.Extra {
		label := "       "
		if i == 0 {
			label = "sources"
		}
		fmt.Fprintf(&b, "\n    %s %s", label, x)
	}
	if e.Note != "" {
		fmt.Fprintf(&b, "\n    note   %s", e.Note)
	}
	if r := strings.TrimSpace(e.Reason); r != "" {
		fmt.Fprintf(&b, "\n    reason %s", strings.ReplaceAll(r, "\n", "\n           "))
	}
	return b.String()
}

// Auditor collects one entry per check. Safe for concurrent use.
type Auditor struct {
	mu       sync.Mutex
	on       bool
	entries  []AuditEntry
	base     RenderAudit
	baseSet  bool
	perCheck map[string]RenderAudit
}

var auditor = &Auditor{}

// EnableAudit turns collection on or off and returns the previous state, so a
// caller can restore it.
//
// Turning it ON discards anything previously collected - a run starts with a
// clean trail. Turning it OFF deliberately KEEPS the entries: `t.Cleanup` runs
// AFTER a test function's deferred calls, so the usual
// `defer EnableAudit(EnableAudit(true))` restore fires before the Cleanup that
// writes the file. Clearing on the way out silently produced an empty audit
// trail from a run that had audited everything.
func EnableAudit(on bool) bool {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	prev := auditor.on
	auditor.on = on
	if on {
		auditor.entries = nil
		auditor.perCheck = nil
		auditor.base, auditor.baseSet = RenderAudit{}, false
	}
	return prev
}

// AuditEnabled reports whether checks should build their audit strings. Checks
// consult this first so nothing is built when auditing is off.
func AuditEnabled() bool {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	return auditor.on
}

// Audit submits one finished check's entry.
func Audit(e AuditEntry) {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	if !auditor.on {
		return
	}
	auditor.entries = append(auditor.entries, e)
}

// AuditEntries returns the collected entries, sorted by check name.
func AuditEntries() []AuditEntry {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	out := append([]AuditEntry(nil), auditor.entries...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// AuditReport renders the whole trail: a header of run facts, then every entry
// in name order, then a tally. header lines are written as given, so the caller
// decides what identifies the run.
func AuditReport(header []string) string {
	entries := AuditEntries()
	var b strings.Builder
	line := strings.Repeat("=", 70)

	b.WriteString(line + "\n")
	b.WriteString("helm chart audit trail\n")
	for _, h := range header {
		b.WriteString("  " + strings.ReplaceAll(h, "\n", "\n  ") + "\n")
	}
	b.WriteString(line + "\n\n")

	var pass, fail, skip int
	for _, e := range entries {
		switch e.Result {
		case "PASS":
			pass++
		case "SKIP":
			skip++
		default:
			fail++
		}
		b.WriteString(e.String())
		b.WriteString("\n\n")
	}

	b.WriteString(line + "\n")
	fmt.Fprintf(&b, "%d checks audited: %d passed, %d failed, %d skipped\n",
		len(entries), pass, fail, skip)
	b.WriteString(line + "\n")
	return b.String()
}

// WriteAuditFile writes the report to path.
func WriteAuditFile(path string, header []string) error {
	if err := os.WriteFile(path, []byte(AuditReport(header)), 0o644); err != nil {
		return fmt.Errorf("writing audit file %s: %w", path, err)
	}
	return nil
}

// --- helpers used while a check builds its entry ---------------------------

func newAudit(name, condition, kind string) *AuditEntry {
	return &AuditEntry{Name: name, Condition: condition, Kind: kind}
}

// first/second tolerate a nil receiver: when auditing is off the check runs with
// a nil entry and every record call is a no-op, so the evaluation code needs no
// `if auditing` branches of its own.
func (e *AuditEntry) first(where string, vals []string) {
	if e == nil {
		return
	}
	e.FirstWhere, e.FirstValues, e.FirstKnown = where, vals, true
}

func (e *AuditEntry) second(where string, vals []string) {
	if e == nil {
		return
	}
	e.SecondWhere, e.SecondValues, e.SecondKnown = where, vals, true
}

// whereFirst / whereSecond record the location BEFORE it is resolved, so a
// check that fails to resolve still says what it was reaching for. Nil-safe for
// the same reason as first/second - never assign these fields directly.
func (e *AuditEntry) whereFirst(where string) {
	if e == nil {
		return
	}
	e.FirstWhere = where
}

func (e *AuditEntry) whereSecond(where string) {
	if e == nil {
		return
	}
	e.SecondWhere = where
}

func (e *AuditEntry) note(msg string) {
	if e == nil {
		return
	}
	e.Note = msg
}

// submit completes the entry from the check's result and hands it over. Called
// once per check, from a single place, so an early return is still recorded.
func (e *AuditEntry) submit(res Result) {
	if e == nil {
		return
	}
	e.Result = outcome(res)
	e.Reason = res.Message
	if r, ok := checkRender(e.Name); ok {
		e.Render = r.Describe()
	}
	Audit(*e)
}

func outcome(r Result) string {
	switch {
	case r.Skipped:
		return "SKIP"
	case r.Passed:
		return "PASS"
	}
	return "FAIL"
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

// describeElement is how a chart location appears in the trail: kind, the
// filter that narrowed it (when it is not the default), and the path.
// describeElement is how a chart location appears in the trail: kind, the
// filter that narrowed it (when it is not the default), and the path.
func describeElement(el Element) string {
	var b strings.Builder
	b.WriteString(el.ManifestKind)
	if f := strings.TrimSpace(el.Filter); f != "" && f != "all" {
		fmt.Fprintf(&b, "[%s]", f)
	}
	fmt.Fprintf(&b, ":%s", el.JSONPath)
	if el.Extract != ExtractNone {
		fmt.Fprintf(&b, " |%s", el.Extract)
	}
	return b.String()
}

// --- render inputs ---------------------------------------------------------
//
// Which values files were applied, IN ORDER, is part of the audit: with several
// -f files the last one wins, so "which files, in what order" is what decides
// the values a check saw. A file that was declared but missing is recorded too -
// the run skips it and carries on, and an audit that showed only the declared
// list would misstate what actually happened.
//
// Most checks share the suite's base render. A check that declares `overrides`,
// its own `valuesPath` or `valuesFilesOnly` renders separately, and its entry
// carries its own render line.

// RenderAudit is the resolved input set of one render.
type RenderAudit struct {
	ValuesFiles     []string // applied, in order - last wins
	MissingFiles    []string // declared but not found, so skipped
	Overrides       map[string]string
	ValuesFilesOnly bool
}

// Describe renders the inputs as unindented lines. The caller indents them to
// suit where they appear - the header indents by 2, an entry by 11 - so the
// indentation lives in one place per context instead of being baked in here and
// patched up afterwards.
func (r RenderAudit) Describe() string { return strings.Join(r.Lines(), "\n") }

// Lines is Describe as separate lines.
func (r RenderAudit) Lines() []string {
	var out []string
	if len(r.ValuesFiles) == 0 {
		out = append(out, "values files: (none - chart defaults)")
	} else {
		out = append(out, "values files applied in order (last wins):")
		for i, f := range r.ValuesFiles {
			out = append(out, fmt.Sprintf("  %d. %s", i+1, f))
		}
	}
	for _, m := range r.MissingFiles {
		out = append(out, "  !  MISSING, skipped: "+m)
	}
	if r.ValuesFilesOnly {
		out = append(out, "valuesFilesOnly: suite-wide `set` dropped")
	}
	if len(r.Overrides) > 0 {
		keys := make([]string, 0, len(r.Overrides))
		for k := range r.Overrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var kv []string
		for _, k := range keys {
			kv = append(kv, k+"="+r.Overrides[k])
		}
		out = append(out, "overrides: "+strings.Join(kv, " "))
	}
	return out
}

// key identifies a render's inputs, so an entry can say "same as the base
// render" instead of repeating the whole list.
func (r RenderAudit) key() string {
	return fmt.Sprintf("%v|%v|%v|%v", r.ValuesFiles, r.MissingFiles, r.Overrides, r.ValuesFilesOnly)
}

// RecordBaseRender stores the render every check shares unless it declares its
// own. Shown once, in the audit header.
func RecordBaseRender(r RenderAudit) {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	auditor.base = r
	auditor.baseSet = true
}

// RecordCheckRender stores the inputs of a render made for one named check.
func RecordCheckRender(name string, r RenderAudit) {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	if auditor.perCheck == nil {
		auditor.perCheck = map[string]RenderAudit{}
	}
	auditor.perCheck[name] = r
}

// BaseRender returns the suite-wide render inputs.
func BaseRender() RenderAudit {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	return auditor.base
}

// checkRender returns this check's own render inputs, if it had one that
// differed from the base.
func checkRender(name string) (RenderAudit, bool) {
	auditor.mu.Lock()
	defer auditor.mu.Unlock()
	r, ok := auditor.perCheck[name]
	if !ok || (auditor.baseSet && r.key() == auditor.base.key()) {
		return RenderAudit{}, false
	}
	return r, true
}
