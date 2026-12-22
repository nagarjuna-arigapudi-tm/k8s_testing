package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// A test that declares `overrides`, its own `valuesPath`, or `valuesFilesOnly`
// cannot be answered from the suite's base render - it needs the chart rendered
// again with different inputs. RenderCache does that at most once per distinct
// input set.
//
// Why a cache and not a render per test: helm costs ~50ms a call, tests run in
// parallel, and several tests usually share the same override (e.g. four checks
// that all need metricsService.enabled=true). Keying on the inputs collapses
// those to one call while keeping each test's render honest.
//
// Concurrency: subtests run in parallel, so every access is under the mutex.
// The lock is held across the helm call on purpose - two goroutines wanting the
// same uncached render should not both shell out. Distinct renders serialise as
// a result, which is the right trade at this scale (a handful of variants).
type RenderCache struct {
	mu      sync.Mutex
	base    RenderConfig
	baseDir string
	byKey   map[string]Manifests
	errs    map[string]error
	calls   int
}

// NewRenderCache prepares a cache over the suite's base render config.
func NewRenderCache(base RenderConfig, baseDir string) *RenderCache {
	return &RenderCache{
		base:    base,
		baseDir: baseDir,
		byKey:   make(map[string]Manifests),
		errs:    make(map[string]error),
	}
}

// configFor builds the RenderConfig a test needs: the suite's base, plus the
// test's own overrides and values files layered on top.
//
// Ordering follows helm: the test's values files come after the suite's (so
// they win), and the test's --set entries override the suite's (and --set beats
// every values file). valuesFilesOnly drops the suite's `set` entirely, for a
// test that wants the values files to speak for themselves.
func (c *RenderCache) configFor(t Test) RenderConfig {
	rc := c.base
	rc.ValuesFiles = append(append(StringList{}, c.base.ValuesFiles...), c.base.ValuesPath...)
	rc.ValuesPath = append(StringList{}, t.ValuesPath...)

	set := map[string]string{}
	if t.IsValuesFilesOnly() {
		// Keep only the keys that select WHAT renders; drop the value baseline
		// so the values files are authoritative. See RenderConfig.AlwaysSet.
		for _, k := range c.base.AlwaysSet {
			if v, ok := c.base.Set[k]; ok {
				set[k] = v
			}
		}
	} else {
		for k, v := range c.base.Set {
			set[k] = v
		}
	}
	for k, v := range t.Overrides {
		set[k] = v
	}
	rc.Set = set
	return rc
}

// renderKey is a stable identity for a render config. Map iteration order is
// random in Go, so the `set` entries are sorted before joining - otherwise the
// same inputs would produce different keys and re-render.
func renderKey(rc RenderConfig) string {
	keys := make([]string, 0, len(rc.Set))
	for k := range rc.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(rc.ReleaseName)
	b.WriteString("|")
	b.WriteString(rc.ChartPath)
	b.WriteString("|f=")
	b.WriteString(strings.Join(rc.ValuesList(), ","))
	b.WriteString("|set=")
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(rc.Set[k])
		b.WriteString(";")
	}
	return b.String()
}

// For returns the manifests this test must be evaluated against, rendering them
// on first request. A render that failed once is not retried - the same error is
// returned to every test sharing that key, so one broken override reports
// consistently instead of shelling out N times.
func (c *RenderCache) For(t Test) (Manifests, error) {
	rc := c.configFor(t)
	key := renderKey(rc)

	c.mu.Lock()
	defer c.mu.Unlock()

	// Recorded on every request, not just on a cache miss: several checks can
	// share one render, and only the first would otherwise get a render line in
	// the audit - the rest would look like they used the suite-wide inputs.
	c.recordAudit(t, rc)

	if m, ok := c.byKey[key]; ok {
		return m, nil
	}
	if err, ok := c.errs[key]; ok {
		return nil, err
	}

	m, err := Render(rc, c.baseDir)
	c.calls++
	if err != nil {
		c.errs[key] = err
		return nil, fmt.Errorf("render for test %q: %w", t.Name, err)
	}
	c.byKey[key] = m
	return m, nil
}

// Warm renders the base configuration and returns it, so the suite still fails
// fast and once if the chart itself does not render.
func (c *RenderCache) Warm() (Manifests, error) { return c.For(Test{}) }

// recordAudit files this render's resolved inputs for the audit trail: which
// values files were actually applied and in what order, which were declared but
// missing, and any per-test overrides. Recorded here because this is the one
// place that knows the RESOLVED inputs - what a check saw, not what was asked
// for. A no-op when auditing is off.
func (c *RenderCache) recordAudit(t Test, rc RenderConfig) {
	if !AuditEnabled() {
		return
	}
	found, missing, _ := rc.ResolveValues(c.baseDir)
	ra := RenderAudit{
		ValuesFiles:     found,
		MissingFiles:    missing,
		Overrides:       t.Overrides,
		ValuesFilesOnly: t.IsValuesFilesOnly(),
	}
	if t.Name == "" { // Warm(): the suite-wide render
		RecordBaseRender(ra)
		return
	}
	RecordCheckRender(t.Name, ra)
}

// Calls reports how many times helm was actually invoked - used by the runner's
// summary so the cost of per-test overrides is visible rather than hidden.
func (c *RenderCache) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}
