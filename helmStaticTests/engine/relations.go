package engine

import (
	"fmt"
	"os"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Dynamic cross-over checks - relations.yaml.
// ===========================================
//
// standards/guardrails assert things about ONE manifest at a time. Relations
// assert things BETWEEN SETS gathered across the whole render:
//
//	every Route targets a Service that exists
//	every Service targetPort names a container port that exists
//	the collector's health port is a port some Service exposes
//
// None of those can be written as a per-manifest constraint, because neither
// side belongs to a single manifest. And none of them should have to be written
// per resource: "every Route" means whatever Routes the chart happens to render,
// today and after someone adds a second one.
//
// WHY `kinds` IS A LIST. The pod-carrying object may be a Deployment, a
// StatefulSet or a DaemonSet - and one chart can use several at once, with
// different Services backed by different kinds. A relation that named a single
// kind would quietly check only some of them: the union of an incomplete set
// still satisfies a Subset test, so it would PASS while missing the very thing
// it was meant to catch. Listing the kinds unions them, so "a container port
// somewhere in this chart" means exactly that.
//
// SKIP vs FAIL, which is the part worth getting right:
//
//   - no manifest of any `from` kind rendered -> SKIP. "Every Route targets a
//     Service" is not violated by a chart with no Routes; reporting a pass would
//     be a lie and reporting a failure would be wrong.
//   - `from` resolved to no values -> SKIP, same reasoning.
//   - `from` has values but `to` resolved to nothing -> FAIL. This is the case a
//     vacuous-truth Subset would call a PASS: routes exist and there are no
//     Services at all.

// KindGroupPrefix marks a kind-group reference inside `kinds`.
//
//	kinds: ["@workloads"]          the group
//	kinds: ["@workloads", "Route"] a group plus a literal kind
const KindGroupPrefix = "@"

// DefaultKindGroups is used when config.yaml declares none.
//
// `workloads` deliberately lists EVERY pod-carrying kind whose pod spec sits at
// $.spec.template.spec - including ReplicaSet, which matters for canary and
// blue/green setups where the canary is a bare ReplicaSet (or a second
// Deployment, or an Argo Rollout) alongside the stable workload.
//
// Leaving a kind out is not a small omission. It breaks in BOTH directions:
//   - missing on a relation's `to` side  -> FALSE FAILURE. The Service's port
//     does exist, just on a kind nothing looked at.
//   - missing on the `from` side         -> SILENT MISS. The canary's probes are
//     never examined at all, and the relation reports skipped or passed.
//
// CronJob is deliberately NOT here. Its pod spec nests under
// $.spec.jobTemplate.spec.template.spec, so adding the kind without also adding
// that path spelling would gather nothing from it - the silent-miss case above,
// wearing a coat. Add both together, with `paths:`, or not at all.
var DefaultKindGroups = map[string][]string{
	"workloads": {"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "Rollout"},
}

// ExpandKindGroups replaces "@group" references in every selector. Unknown
// groups are an error rather than an empty expansion: a typo would otherwise
// silently narrow a relation to nothing.
func ExpandKindGroups(rs []Relation, groups map[string][]string) []error {
	if len(groups) == 0 {
		groups = DefaultKindGroups
	}
	var errs []error
	expand := func(where string, sel *Selector) {
		out := make(StringList, 0, len(sel.Kinds))
		seen := map[string]bool{}
		for _, k := range sel.Kinds {
			list := []string{k}
			if strings.HasPrefix(k, KindGroupPrefix) {
				name := strings.TrimPrefix(k, KindGroupPrefix)
				g, ok := groups[name]
				if !ok {
					errs = append(errs, fmt.Errorf("%s: unknown kind group %q (declared: %s)",
						where, name, strings.Join(groupNames(groups), ", ")))
					continue
				}
				list = g
			}
			for _, kind := range list {
				if !seen[kind] {
					seen[kind] = true
					out = append(out, kind)
				}
			}
		}
		sel.Kinds = out
	}
	for i := range rs {
		expand(rs[i].Name+".from", &rs[i].From)
		expand(rs[i].Name+".to", &rs[i].To)
	}
	return errs
}

func groupNames(groups map[string][]string) []string {
	out := make([]string, 0, len(groups))
	for k := range groups {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Selector gathers one side of a relation: a set of values drawn from every
// manifest of any of `kinds`.
type Selector struct {
	Kinds   StringList `yaml:"kinds"`
	Filter  string     `yaml:"filter,omitempty"` // all (default) | name=X | <jsonPath>=X
	Path    string     `yaml:"path,omitempty"`
	Paths   StringList `yaml:"paths,omitempty"` // several paths, unioned
	Extract Extract    `yaml:"extract,omitempty"`
}

// pathList is every path this side gathers.
func (s Selector) pathList() []string {
	out := make([]string, 0, len(s.Paths)+1)
	if strings.TrimSpace(s.Path) != "" {
		out = append(out, s.Path)
	}
	out = append(out, s.Paths...)
	return out
}

func (s Selector) describe() string {
	return fmt.Sprintf("%s:%s", strings.Join(s.Kinds, "|"), strings.Join(s.pathList(), " + "))
}

// Relation is one dynamic cross-over check.
type Relation struct {
	// Source is the policy file it came from - "standard" or "guardrail" - and
	// is what its check name is prefixed with. Set at load time, not in YAML.
	Source    string    `yaml:"-"`
	Name      string    `yaml:"name"`
	Describe  string    `yaml:"describe,omitempty"`
	Enabled   *bool     `yaml:"enabled,omitempty"`
	Condition Condition `yaml:"condition"`
	From      Selector  `yaml:"from"`
	To        Selector  `yaml:"to"`
}

func (r Relation) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// RelationName is the stable check name: <source>/<Name>, e.g.
// standard/EveryRouteTargetsAService. Usable with `go test -run` and with
// only:/disabled: in config.yaml, so `only: [guardrail/*]` selects an org
// unit's guardrails INCLUDING their relations.
//
// A per-manifest constraint from the same file is named <source>/<Kind>/<path>,
// so the two never collide: a relation name has no Kind segment.
func RelationName(r Relation) string {
	src := r.Source
	if src == "" {
		src = "relation"
	}
	return src + "/" + r.Name
}

// RelationsKey is the reserved top-level key that carries cross-over checks
// inside a policy file.
//
// It is LOWERCASE on purpose. Every other top-level key in standards.yaml /
// guardrails.yaml is a Kubernetes kind, and kinds are PascalCase by convention
// and by API machinery, so a lowercase key cannot be mistaken for one.
const RelationsKey = "relations"

// Policy is one policy file: per-manifest constraints plus cross-over relations.
//
// Both live in the same file so there are only TWO policy files to maintain -
// a corporate standards.yaml and an org-unit guardrails.yaml - rather than one
// pair per mechanism.
type Policy struct {
	Entries   []Entry
	Relations []Relation
}

// LoadPolicy reads a policy file: the manifest-shaped constraints and, under
// the reserved `relations:` key, the cross-over checks. source labels both, and
// becomes the prefix of every check name from this file.
func LoadPolicy(path, source string, tmplCtx interface{}, kvLists []string) (*Policy, error) {
	entries, err := ParseConstraintFile(path, tmplCtx, kvLists)
	if err != nil {
		return nil, err
	}
	rels, err := loadRelationsFrom(path)
	if err != nil {
		return nil, err
	}
	for i := range rels {
		rels[i].Source = source
	}
	return &Policy{Entries: entries, Relations: rels}, nil
}

// loadRelationsFrom pulls the `relations:` key out of a policy file.
func loadRelationsFrom(path string) ([]Relation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	node, ok := top[RelationsKey]
	if !ok {
		return nil, nil
	}
	var out []Relation
	if err := node.Decode(&out); err != nil {
		return nil, fmt.Errorf("parsing %s: %s: %w", path, RelationsKey, err)
	}
	return out, nil
}

// ValidateRelations reports every problem in the file at once.
func ValidateRelations(rs []Relation) []error {
	var errs []error
	seen := map[string]bool{}
	for i, r := range rs {
		where := r.Name
		if where == "" {
			where = fmt.Sprintf("relations[%d]", i)
			errs = append(errs, fmt.Errorf("%s: name is required", where))
		}
		if seen[r.Name] && r.Name != "" {
			errs = append(errs, fmt.Errorf("%s: duplicate relation name", where))
		}
		seen[r.Name] = true
		if !knownConditions[r.Condition] {
			errs = append(errs, fmt.Errorf("%s: unknown condition %q (valid: %s)",
				where, r.Condition, conditionList()))
		}
		for side, sel := range map[string]Selector{"from": r.From, "to": r.To} {
			if len(sel.Kinds) == 0 {
				errs = append(errs, fmt.Errorf("%s.%s: at least one kind is required", where, side))
			}
			if len(sel.pathList()) == 0 {
				errs = append(errs, fmt.Errorf("%s.%s: path or paths is required", where, side))
			}
			if !knownExtracts[sel.Extract] {
				errs = append(errs, fmt.Errorf("%s.%s: unknown extract %q", where, side, sel.Extract))
			}
		}
	}
	return errs
}

// gathered is one resolved side: the value set, plus who contributed what.
type gathered struct {
	values    []string
	sources   []string // "Route/my-app-route -> my-app-service"
	manifests int
}

// gather resolves a selector across every manifest of every listed kind.
// A kind that rendered nothing is not an error - the union is over what exists.
func gather(sel Selector, m Manifests) (gathered, error) {
	var g gathered
	seen := map[string]bool{}
	for _, kind := range sel.Kinds {
		var ofKind []Doc
		for _, d := range m {
			if d.Kind == kind {
				ofKind = append(ofKind, d)
			}
		}
		if len(ofKind) == 0 {
			continue // this kind simply is not in the chart
		}
		if f := strings.TrimSpace(sel.Filter); f != "" && f != "all" {
			matched, err := m.Select(kind, sel.Filter)
			if err != nil {
				continue // filter matched nothing of this kind
			}
			ofKind = matched
		}
		for _, d := range ofKind {
			g.manifests++
			// One source line per MANIFEST, not per path: a selector with two
			// paths (liveness + readiness) would otherwise list the same
			// manifest twice and read like two separate contributors.
			var perDoc []string
			for _, p := range sel.pathList() {
				vals, err := EvalPath(p, d.Body)
				if err != nil {
					return g, fmt.Errorf("path %q on %s/%s: %w", p, d.Kind, d.Name, err)
				}
				perDoc = append(perDoc, applyExtract(sel.Extract, vals)...)
			}
			if len(perDoc) == 0 {
				continue // this manifest has nothing at these paths
			}
			g.sources = append(g.sources,
				fmt.Sprintf("%s/%s -> %s", d.Kind, d.Name, joinSet(perDoc)))
			for _, v := range perDoc {
				if !seen[v] {
					seen[v] = true
					g.values = append(g.values, v)
				}
			}
		}
	}
	sort.Strings(g.values)
	sort.Strings(g.sources)
	return g, nil
}

// RunRelation evaluates one dynamic cross-over check.
func RunRelation(r Relation, m Manifests) Result {
	name := RelationName(r)

	var au *AuditEntry
	if AuditEnabled() {
		au = newAudit(name, string(r.Condition), "relation")
		au.whereFirst(r.From.describe())
		au.whereSecond(r.To.describe())
	}
	res := runRelation(r, m, au)
	au.submit(res)
	return res
}

func runRelation(r Relation, m Manifests, au *AuditEntry) Result {
	name := RelationName(r)

	from, err := gather(r.From, m)
	if err != nil {
		au.note("from side could not be resolved")
		return fail(name, fmt.Sprintf("from: %v", err))
	}
	to, err := gather(r.To, m)
	if err != nil {
		au.note("to side could not be resolved")
		return fail(name, fmt.Sprintf("to: %v", err))
	}

	au.first(r.From.describe(), from.values)
	au.second(r.To.describe(), to.values)
	if au != nil {
		au.Extra = append(au.Extra, describeSources("from", r.From, from)...)
		au.Extra = append(au.Extra, describeSources("to", r.To, to)...)
	}

	// Nothing to relate: the requirement is about whatever exists, and nothing
	// does. Reporting a pass would claim a check that never ran.
	if from.manifests == 0 {
		return skip(name, fmt.Sprintf("no %s manifests rendered", strings.Join(r.From.Kinds, "/")))
	}
	if len(from.values) == 0 {
		return skip(name, fmt.Sprintf("%s matched no values on %d %s manifest(s)",
			strings.Join(r.From.pathList(), " + "), from.manifests, strings.Join(r.From.Kinds, "/")))
	}
	// from has values and to has none: exactly the case a Subset would call
	// vacuously true if it were handed two empty sets.
	if len(to.values) == 0 {
		return fail(name, fmt.Sprintf(
			"%s yielded %s, but %s yielded nothing across %d %s manifest(s) - there is nothing for it to relate to",
			r.From.describe(), joinSet(from.values), r.To.describe(),
			to.manifests, strings.Join(r.To.Kinds, "/")))
	}

	if msg := evalCondition(r.Condition, from.values, to.values); msg != "" {
		return fail(name, fmt.Sprintf("%s\n    from %s -> %s\n    to   %s -> %s\n%s",
			msg, r.From.describe(), joinSet(from.values),
			r.To.describe(), joinSet(to.values),
			indentLines(strings.Join(describeSources("from", r.From, from), "\n"), "    ")))
	}
	return pass(name)
}

// describeSources lists which manifest contributed which values - "the list of
// routes", rather than only the union they add up to.
func describeSources(side string, sel Selector, g gathered) []string {
	if len(g.sources) == 0 {
		return nil
	}
	out := make([]string, 0, len(g.sources)+1)
	out = append(out, fmt.Sprintf("%s (%d manifest(s) of %s):",
		side, g.manifests, strings.Join(sel.Kinds, "/")))
	for _, s := range g.sources {
		out = append(out, "  "+s)
	}
	return out
}

func indentLines(s, pad string) string {
	if s == "" {
		return ""
	}
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}
