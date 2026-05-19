// Package dependency turns a selected set of tests plus their declared
// (in code) and explicit (in config) dependencies into a deterministic
// execution order. Cycles are reported as errors rather than panicking
// so that misconfiguration surfaces with a useful message.
package dependency

import (
	"fmt"
	"sort"

	"github.com/k8s-testing/ktest/pkg/framework"
)

// Edge is a single "from depends on to" relationship.
type Edge struct {
	From string // test that needs something else first
	To   string // the prerequisite
}

// Resolve returns the input tests in dependency-respecting order.
//
// extraEdges supplies dependencies declared in the config file on top of
// the implicit Test.DependsOn edges. Dependencies that point at tests
// not in `selected` are silently skipped — the caller decides whether
// that's a problem (Validate handles that case explicitly).
func Resolve(selected []framework.Test, extraEdges []Edge) ([]framework.Test, error) {
	idx := make(map[string]framework.Test, len(selected))
	for _, t := range selected {
		idx[t.ID] = t
	}

	// Build adjacency lists. We do a Kahn topological sort on the
	// "depends on" graph: an edge from A to B means A must run after B.
	indegree := make(map[string]int, len(selected))
	adj := make(map[string][]string, len(selected))
	for _, t := range selected {
		indegree[t.ID] = 0
	}
	addEdge := func(from, to string) {
		if _, ok := idx[from]; !ok {
			return
		}
		if _, ok := idx[to]; !ok {
			return
		}
		adj[to] = append(adj[to], from)
		indegree[from]++
	}
	for _, t := range selected {
		for _, dep := range t.DependsOn {
			addEdge(t.ID, dep)
		}
	}
	for _, e := range extraEdges {
		addEdge(e.From, e.To)
	}

	// Initial frontier: tests with no prerequisites. Sort for
	// determinism — without this, the order would depend on map
	// iteration which kills reproducibility.
	var frontier []string
	for id, n := range indegree {
		if n == 0 {
			frontier = append(frontier, id)
		}
	}
	sort.Strings(frontier)

	var order []framework.Test
	for len(frontier) > 0 {
		// pop the smallest ID for stable output
		id := frontier[0]
		frontier = frontier[1:]
		order = append(order, idx[id])

		neighbors := append([]string(nil), adj[id]...)
		sort.Strings(neighbors)
		for _, n := range neighbors {
			indegree[n]--
			if indegree[n] == 0 {
				frontier = append(frontier, n)
				sort.Strings(frontier)
			}
		}
	}

	if len(order) != len(selected) {
		return nil, fmt.Errorf("dependency cycle detected among: %s",
			remainingNodes(indegree))
	}
	return order, nil
}

// Validate reports dependencies that reference unknown or unselected
// tests. It does not return an error itself — the caller decides whether
// missing deps are fatal (probably yes) or skippable (e.g. when a
// dependency is itself in a different category).
func Validate(selected []framework.Test, extraEdges []Edge) []string {
	sel := make(map[string]bool, len(selected))
	for _, t := range selected {
		sel[t.ID] = true
	}
	var problems []string
	for _, t := range selected {
		for _, dep := range t.DependsOn {
			if !sel[dep] {
				if _, known := framework.Lookup(dep); known {
					problems = append(problems, fmt.Sprintf(
						"test %q depends on %q which is not in the selection", t.ID, dep))
				} else {
					problems = append(problems, fmt.Sprintf(
						"test %q depends on unknown test %q", t.ID, dep))
				}
			}
		}
	}
	for _, e := range extraEdges {
		if !sel[e.From] {
			problems = append(problems, fmt.Sprintf(
				"explicit dep: %q not in selection", e.From))
		}
		if !sel[e.To] {
			problems = append(problems, fmt.Sprintf(
				"explicit dep: prerequisite %q not in selection", e.To))
		}
	}
	return problems
}

func remainingNodes(indegree map[string]int) string {
	var rem []string
	for id, n := range indegree {
		if n > 0 {
			rem = append(rem, id)
		}
	}
	sort.Strings(rem)
	out := ""
	for i, r := range rem {
		if i > 0 {
			out += ", "
		}
		out += r
	}
	return out
}
