package engine

import (
	"strings"
	"sync"
	"testing"
)

func serviceDocs(name, svcType string) Manifests {
	return Manifests{{
		Kind: "Service", Name: name,
		Body: map[string]interface{}{
			"kind":     "Service",
			"metadata": map[string]interface{}{"name": name},
			"spec":     map[string]interface{}{"type": svcType},
		},
	}}
}

func typeCheck(name, want string) Test {
	return Test{
		Name: name, Kind: KindValue, Condition: CondEqual,
		FirstElement:  Element{ManifestKind: "Service", Filter: "name=svc", JSONPath: "$.spec.type"},
		SecondElement: Element{Values: StringList{want}},
	}
}

// The entry has to carry all five things, or it is not a trail: which check,
// what it asked for, what it found, how they had to relate, how it came out.
func TestAuditEntryCarriesTheFiveFields(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	RunTest(typeCheck("MainServiceType", "ClusterIP"), serviceDocs("svc", "ClusterIP"))

	entries := AuditEntries()
	if len(entries) != 1 {
		t.Fatalf("expected one entry, got %d", len(entries))
	}
	rec := entries[0].String()
	for _, want := range []string{
		"check=MainServiceType",    // 1. which check
		"$.spec.type",              // 2. the path asked for
		"[ClusterIP]",              // 3. the values found
		"condition=Equal",          // 4. how they had to relate
		"result=PASS",              // 5. the outcome
		"name=svc",                 // the filter that narrowed it
		"second expected (inline)", // where the expectation came from
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("entry is missing %q\n  entry: %s", want, rec)
		}
	}
}

func TestAuditRecordsFailureReason(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	RunTest(typeCheck("TypeIsClusterIP", "ClusterIP"), serviceDocs("svc", "NodePort"))

	rec := AuditEntries()[0].String()
	for _, want := range []string{"result=FAIL", "[NodePort]", "reason "} {
		if !strings.Contains(rec, want) {
			t.Errorf("failing entry is missing %q\n  entry: %s", want, rec)
		}
	}
}

// Nothing is collected while audit is off.
func TestAuditCollectsNothingWhenOff(t *testing.T) {
	// Enable first purely to CLEAR: entries deliberately survive being turned
	// off (see TestDisablingAuditKeepsCollectedEntries), so anything an earlier
	// test collected would otherwise still be there and this would pass or fail
	// depending on test order.
	prev := EnableAudit(true)
	EnableAudit(false)
	defer EnableAudit(prev)

	RunTest(typeCheck("X", "ClusterIP"), serviceDocs("svc", "ClusterIP"))
	if got := AuditEntries(); len(got) != 0 {
		t.Errorf("collected %d entries with audit off; want 0", len(got))
	}
}

// Turning audit OFF must not discard what was collected: t.Cleanup runs AFTER a
// test's deferred calls, so the restore fires before the file is written. This
// once produced an empty audit trail from a run that had audited everything.
func TestDisablingAuditKeepsCollectedEntries(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	RunTest(typeCheck("Kept", "ClusterIP"), serviceDocs("svc", "ClusterIP"))
	EnableAudit(false)
	if got := AuditEntries(); len(got) != 1 {
		t.Fatalf("entries were discarded when audit was turned off: got %d, want 1", len(got))
	}
}

// Entries arrive from parallel checks, but the report must be identical between
// runs - otherwise two audit files of the same chart cannot be diffed.
func TestAuditReportIsDeterministicUnderConcurrency(t *testing.T) {
	report := func() string {
		defer EnableAudit(EnableAudit(true))
		names := []string{"Zeta", "Alpha", "Mike", "Bravo", "Yankee"}
		var wg sync.WaitGroup
		for _, n := range names {
			wg.Add(1)
			go func(n string) {
				defer wg.Done()
				RunTest(typeCheck(n, "ClusterIP"), serviceDocs("svc", "ClusterIP"))
			}(n)
		}
		wg.Wait()
		return AuditReport([]string{"chart: fixed"})
	}

	first := report()
	for i := 0; i < 5; i++ {
		if got := report(); got != first {
			t.Fatalf("report differed between runs despite identical input\n--- run %d ---\n%s", i, got)
		}
	}
	// sorted by name, not completion order
	idx := func(s string) int { return strings.Index(first, "check="+s) }
	for _, pair := range [][2]string{{"Alpha", "Bravo"}, {"Bravo", "Mike"}, {"Mike", "Yankee"}, {"Yankee", "Zeta"}} {
		if idx(pair[0]) > idx(pair[1]) {
			t.Errorf("%s should appear before %s", pair[0], pair[1])
		}
	}
	if !strings.Contains(first, "5 checks audited: 5 passed, 0 failed, 0 skipped") {
		t.Error("report is missing the tally")
	}
}

// Every entry must be contiguous: one check's lines are never split by another
// check's, which is the whole reason an entry is built first and submitted whole.
func TestAuditEntriesAreContiguous(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	var wg sync.WaitGroup
	for _, n := range []string{"One", "Two", "Three", "Four"} {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			RunTest(typeCheck(n, "ClusterIP"), serviceDocs("svc", "ClusterIP"))
		}(n)
	}
	wg.Wait()

	for _, e := range AuditEntries() {
		lines := strings.Split(e.String(), "\n")
		if !strings.HasPrefix(lines[0], "check=") {
			t.Errorf("entry does not start with its header: %q", lines[0])
		}
		for _, l := range lines[1:] {
			if strings.HasPrefix(l, "check=") {
				t.Errorf("a second check's header appeared inside one entry:\n%s", e.String())
			}
		}
	}
}

// Which values files were applied, IN ORDER, is part of the audit: with several
// -f files the last one wins, so the order is what decides the values a check
// saw. A declared-but-missing file must show too - the run skips it, and a trail
// listing only what was declared would misstate what actually happened.
func TestRenderAuditListsValuesFilesInOrder(t *testing.T) {
	r := RenderAudit{
		ValuesFiles:  []string{"/base.yaml", "/overlay.yaml"},
		MissingFiles: []string{`values file "./gone.yaml" not found`},
		Overrides:    map[string]string{"b": "2", "a": "1"},
	}
	got := r.Describe()

	i1, i2 := strings.Index(got, "1. /base.yaml"), strings.Index(got, "2. /overlay.yaml")
	if i1 < 0 || i2 < 0 {
		t.Fatalf("values files are not numbered in order:\n%s", got)
	}
	if i1 > i2 {
		t.Errorf("files listed out of order - order is what decides the winner:\n%s", got)
	}
	if !strings.Contains(got, "last wins") {
		t.Error("description should say the last file wins")
	}
	if !strings.Contains(got, "MISSING, skipped") || !strings.Contains(got, "gone.yaml") {
		t.Errorf("a declared-but-missing file must be recorded:\n%s", got)
	}
	// overrides sorted, so the trail is diffable between runs
	if !strings.Contains(got, "overrides: a=1 b=2") {
		t.Errorf("overrides should be listed in sorted order:\n%s", got)
	}
}

func TestRenderAuditNoValuesFiles(t *testing.T) {
	if got := (RenderAudit{}).Describe(); !strings.Contains(got, "none - chart defaults") {
		t.Errorf("a render with no values files should say so plainly, got: %s", got)
	}
}

// A check whose render matches the suite-wide one carries no render line - the
// header already says it. A check with different inputs must carry its own.
func TestCheckRenderOnlyWhenItDiffersFromBase(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	base := RenderAudit{ValuesFiles: []string{"/base.yaml"}}
	RecordBaseRender(base)

	RecordCheckRender("Same", base)
	if _, ok := checkRender("Same"); ok {
		t.Error("a check rendering with the base inputs should not repeat them")
	}

	RecordCheckRender("Different", RenderAudit{
		ValuesFiles: []string{"/base.yaml"},
		Overrides:   map[string]string{"x": "1"},
	})
	if _, ok := checkRender("Different"); !ok {
		t.Error("a check with its own overrides must record its render inputs")
	}
}
