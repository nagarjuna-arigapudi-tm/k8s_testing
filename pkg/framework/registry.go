package framework

import (
	"fmt"
	"sort"
	"sync"
)

// Registry is the global catalog of tests known to this binary.
// Test packages call Register() from init(); the runner reads it.
//
// Engines (terratest etc.) are registered into a separate, smaller
// registry by their respective packages.
var (
	testRegistryMu sync.RWMutex
	testRegistry   = map[string]Test{}

	engineRegistryMu sync.RWMutex
	engineRegistry   = map[string]Engine{}
)

// Register adds a Test to the global catalog. It panics on duplicate IDs
// since duplicates indicate a programmer error (two packages claiming
// the same name) that cannot be safely recovered from at runtime.
func Register(t Test) {
	if t.ID == "" {
		panic("framework: Register called with empty Test.ID")
	}
	if t.Run == nil {
		panic(fmt.Sprintf("framework: Test %q has nil Run", t.ID))
	}
	testRegistryMu.Lock()
	defer testRegistryMu.Unlock()
	if _, exists := testRegistry[t.ID]; exists {
		panic(fmt.Sprintf("framework: duplicate test ID %q", t.ID))
	}
	if t.App == "" {
		t.App = AppGeneric
	}
	testRegistry[t.ID] = t
}

// Lookup returns the Test with the given ID and whether it exists.
func Lookup(id string) (Test, bool) {
	testRegistryMu.RLock()
	defer testRegistryMu.RUnlock()
	t, ok := testRegistry[id]
	return t, ok
}

// All returns every registered test, sorted by ID for stable iteration.
func All() []Test {
	testRegistryMu.RLock()
	defer testRegistryMu.RUnlock()
	out := make([]Test, 0, len(testRegistry))
	for _, t := range testRegistry {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RegisterEngine adds an execution engine. Engines are looked up by name
// from config files.
func RegisterEngine(e Engine) {
	if e == nil || e.Name() == "" {
		panic("framework: RegisterEngine called with nil or unnamed engine")
	}
	engineRegistryMu.Lock()
	defer engineRegistryMu.Unlock()
	if _, exists := engineRegistry[e.Name()]; exists {
		panic(fmt.Sprintf("framework: duplicate engine %q", e.Name()))
	}
	engineRegistry[e.Name()] = e
}

// Engine returns the engine registered under the given name.
func EngineByName(name string) (Engine, bool) {
	engineRegistryMu.RLock()
	defer engineRegistryMu.RUnlock()
	e, ok := engineRegistry[name]
	return e, ok
}

// EngineNames returns the names of all registered engines.
func EngineNames() []string {
	engineRegistryMu.RLock()
	defer engineRegistryMu.RUnlock()
	names := make([]string, 0, len(engineRegistry))
	for n := range engineRegistry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
