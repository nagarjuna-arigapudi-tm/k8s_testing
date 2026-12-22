# Technical design

How this suite is built and why. Companion documents:

- `HOWTO.md` - task-oriented recipes ("how do I check that...")
- `../schemacheck/README.md` - the reference for every field and condition
- `../HANDOVER.md` - where to change what, and the traps

This replaces the former `TECHNICAL_DESIGN.md` and `TEST_NAMING_EXPLAINED.md`,
which described the deleted `helmTests` package.

---

## 1. The problem

A Helm chart is a program that emits YAML. Almost every defect in one is a
*disagreement between two places*:

- the Service targets port `http`; the container no longer declares a port by
  that name
- the Route forwards to `my-app-svc`; the Service is called `my-app-service`
- the probe checks `8080`; the collector moved its health endpoint to `8081`

None of these are syntax errors. `helm lint` passes. `helm template` succeeds.
The chart installs. It just does not work, and it fails at deploy time in an
environment where the feedback loop is measured in minutes.

So: **render the chart and assert on the rendered manifests**, in CI, without a
cluster.

## 2. Three mechanisms, and why three

| mechanism | asserts | lives in |
|---|---|---|
| **explicit tests** | one named fact, on locations you point at | `tests.yaml` |
| **per-manifest constraints** | a rule that every manifest of a kind must satisfy | `standards.yaml` / `guardrails.yaml` |
| **cross-over relations** | a relation between SETS gathered across the whole render | the `relations:` key of those same files |

They are not redundant; each covers what the others cannot.

**Explicit tests** are for facts with a name worth having in a failure report -
`CredentialsPathIsMounted`. You point at both sides. They *union* values across
resources on purpose, because the assertion is about the sets.

**Per-manifest constraints** are policy: "every Deployment's container runs as
non-root". You do not want to name each Deployment, and when one violates it you
want *that one named*. So a constraint generates one test per leaf, and each
test evaluates every manifest of its kind **independently** - the opposite of
the explicit tests' union, deliberately.

**Relations** exist because some requirements belong to no single manifest.
"Every Route targets a Service that exists" is about the *set* of Route targets
versus the *set* of Service names. Neither side is one resource, and neither
side should have to be listed by hand: "every Route" must keep meaning that
after someone adds a second one.

## 3. The rule everything else serves

> **A check that cannot fail is worse than no check.**

It costs the same to run, reports green, and buys nothing. Most of the design is
downstream of that:

- **A path that matches nothing FAILS.** It does not pass vacuously. A check
  whose path has quietly stopped existing is precisely the regression this suite
  exists to catch. Opt out per test with `allowMissing: true`, only where the
  element is genuinely optional.
- **An empty `to` side of a relation FAILS.** `Subset` against an empty set is
  vacuously true. Routes existing with no Services at all is a bug, not a pass.
- **An absent `from` side SKIPS, and says so.** "Every Route targets a Service"
  is not violated by a chart with no Routes. Reporting a pass would claim a
  check that never ran.
- **A check that covers several kinds is EXPANDED, not unioned.** `context.kinds`
  declares each kind with its own paths, and a check referencing `{{ .Kind }}` is
  emitted once per kind. Unioning them behind one path would give one verdict for
  three objects — enough to say something is broken, never enough to say which,
  and impossible where the paths differ (a CronJob nests its pod spec under
  `jobTemplate`; a DaemonSet has no replicas). A check that does not reference the
  kind is kept once, so the count never inflates with copies of one assertion.
- **A kind a check cannot hold for is excluded explicitly** (`kinds: [Deployment,
  StatefulSet]`), not left to fail. The hazard runs the other way: excluding a
  kind whose check would have passed is indistinguishable from coverage, so the
  exclusion has to state a fact about Kubernetes, not hide a red.
- **A check that does not suit the chart is DISABLED, not reshaped.** The suite
  is a kit and the sample chart is a fixture; narrowing a check until it passes
  on one chart is how it becomes a check that cannot fail. The distinction worth
  holding: a restriction that would still be correct on a *different* chart (a
  DaemonSet has no replicas) belongs on the check; one that is only true here
  belongs in `disabled:`.
- **Five checks are deliberately red.** Four guardrails encode limits the sample
  chart violates; one is a real chart defect. They are a permanent live proof
  that the machinery still reports failures. **A fully green run means something
  stopped being checked.**
- **Mutation testing.** `mutation_test.go` breaks the chart one fact at a time
  and asserts the right checks go red. `NOT CAUGHT` is the interesting result.

## 4. Everything is data

Adding, changing or removing a check never touches Go and never recompiles.
Six data files; the `engine/` package knows nothing about this chart.

The reason is not elegance. It is that a check expressed in Go accretes helper
functions, and helper functions accrete assumptions, and eventually the suite
only works for one chart. Keeping checks in data means the same engine serves
every chart, and the thing you copy next to a new chart is nine files of YAML
and three of test wiring.

### The kit / engine split

```
suite_test.go  render_test.go  mutation_test.go   <- the runner
*.yaml                                            <- what you edit
engine/                                           <- implementation, chart-agnostic
```

Data files resolve against the **working directory**, which `go test` sets to
the package under test. That is what lets one engine serve many charts: each
chart gets its own kit directory, and the engine is an import, not a copy.

An earlier version resolved them with `runtime.Caller`, relative to the package
source. That broke the moment the engine moved into its own directory, and it
would have been wrong for a shared engine anyway.

## 5. Architecture

### Components

```
                       config.yaml
              (controls + context: + defaults:)
                            |
                            v
  tests.yaml  ------> LoadSuite (template-expanded) ----+
  standards.yaml ---> LoadPolicy -> Entries + Relations |
  guardrails.yaml --> LoadPolicy -> Entries + Relations |
  config.control --> LoadControlValues                      |
                                                        v
                                              +--------------------+
   my-app-chart/ --> RenderCache --> helm --> |   Manifests        |
                     (caches per                 (parsed docs)     |
                      input set)               +--------------------+
                                                        |
                     +----------------------------------+
                     v                v                 v
                  RunTest    RunConstraintEntry     RunRelation
                     |                |                 |
                     +--------> Result + AuditEntry <---+
                                      |
                          suite_test.go: subtests + summary
                                      |
                                  audit.log
```

| package file | responsibility |
|---|---|
| `schema.go` | the explicit-test schema, `Suite`, validation |
| `constraints.go` | walks a manifest-shaped policy file into `[]Entry`; the leaf DSL |
| `relations.go` | cross-over checks: `Selector`, `Relation`, `LoadPolicy`, kind groups |
| `dynamic.go` | names and evaluates one constraint entry, per manifest |
| `runner.go` | evaluates one explicit test |
| `conditions.go` | every comparison (`Equal`, `Subset`, `EachUnder`, ...) |
| `jsonpath.go` | the path evaluator (small subset, on purpose) |
| `render.go` | `helm template` shell-out, doc parsing, `Select`/filter |
| `rendercache.go` | one render per distinct input set |
| `values.go` | values-file resolution, ordering, missing-file policy |
| `context.go` | the `tests.yaml` template context and path helpers |
| `config.go` | the one control file: platform, log level, audit, only/disabled, exclusions, kind groups, values files, `context:`, `defaults:` |
| `prune.go` | element-level exclusions, on a deep copy |
| `defaults.go` | the passive expected-value lookup |
| `audit.go` | the per-check audit trail |
| `logging.go` | levels and sinks |
| `quantity.go` `helpers.go` `paths.go` | quantities, small helpers, file locations |

### Data flow of one run

1. **Load** - `config.yaml` first (it decides platform, logging, audit,
   selection). Then config.yaml's `context:`, then the data files. `tests.yaml` is
   expanded as a Go template *before* it is parsed as YAML.
2. **Validate** - schema, config, relations. Everything reports at once rather
   than failing on the first problem.
3. **Render** - `RenderCache.Warm()` does the base render, so a chart that does
   not render at all fails once, here, rather than inside every subtest. Tests
   declaring `overrides` get their own render, cached on the resolved inputs.
4. **Evaluate** - three groups of parallel subtests: `explicit`, `standard`,
   `guardrail`. Each check produces a `Result` and, when auditing, an
   `AuditEntry`.
5. **Report** - the summary prints in `t.Cleanup`; the audit file is written
   after every subtest has finished, sorted.

### Concurrency

Checks are parallel subtests. Three things are shared and each is handled
explicitly:

- **The rendered manifests** are read-only after `Warm()`. Element-level
  exclusions therefore prune a **deep copy** (`prune.go`) - mutating the shared
  render would corrupt other checks.
- **The render cache** holds its mutex across the helm call, so two goroutines
  wanting the same uncached render do not both shell out.
- **The audit collector** takes a lock per submission, and each entry is built
  whole before submission, so entries never interleave.

Verified `-race` clean.

### Extension points

| to add | touch | register in |
|---|---|---|
| a condition | `conditions.go` | `knownConditions` (`schema.go`) |
| an extract transform | `applyExtract` (`runner.go`) | `knownExtracts` |
| a JSONPath form | `jsonpath.go` | the tokenizer's `case` |
| a workload kind | nothing - it is data | `config.yaml` `kindGroups` |
| a key/value list field | nothing - it is data | `config.yaml` `keyValueLists` |

The pattern: anything chart-specific is data; anything that is a new *kind of
comparison* is Go, and must be registered so validation rejects a typo instead
of silently accepting it.

### Failure handling

| situation | behaviour |
|---|---|
| chart does not render | fatal, once, before any subtest |
| a declared values file is missing | warning; skipped; the run continues |
| **all** declared values files missing | fatal - rendering chart defaults would test something nobody asked for |
| a path is malformed | error, named |
| a path matches nothing | **failure** (not a pass), unless `allowMissing` |
| a policy file names an unknown kind group | fatal at startup |
| an unknown condition / extract / platform / log level | fatal at startup |

## 6. Naming

Every check has a stable name, derived only from its inputs, so it works with
`go test -run`, with `only:`/`disabled:` in `config.yaml`, and in the audit
trail.

| kind of check | name |
|---|---|
| explicit test | `ContainerImageTagIsPinned` |
| per-manifest constraint | `standard/Deployment/spec.template.spec.containers(my-app).image` |
| relation | `standard/EveryRouteTargetsAService` |

The `<source>/` prefix is the **policy file it came from**, which is what makes
corporate standards and an org unit's guardrails separable: `only: ["guardrail/*"]`
selects one org's entire policy, per-manifest limits and relations together.

A constraint name has a Kind segment; a relation name does not. They never
collide.

The path label compacts the JSONPath: `$.` dropped, `['k']` -> `.k`,
`[?(@.name=='X')]` -> `(X)`, `[*]` -> `[]`, `/` and spaces -> `_`. Stable across
runs, so a name in yesterday's audit still selects the same check today.

## 7. Auditability

`audit: true` writes one entry per check: the name, the paths asked for, the
values found, the condition, the result. Plus a header recording the chart,
release, platform, workload and **the values files in the order they were
applied**, including any declared-but-missing ones that were skipped.

A green run says every check passed. It does not say *what was compared*. The
audit does, and that is what an auditor actually asks for.

Two properties worth preserving:

- **Each entry is built while its check runs and submitted whole.** Checks are
  parallel subtests; writing lines as they go would interleave half-entries from
  a dozen checks.
- **Entries are sorted and written once at the end**, so the file is identical
  between runs of the same chart. Two audit files can be diffed, and a
  difference is a change in the chart, not in scheduling.

## 8. Decisions taken deliberately

**The two template contexts are NOT unified.** `tests.yaml` renders against
config.yaml's `context:` (release name, workload profile, path helpers);
`standards`/`guardrails`/`defaults` get only `{{ .Release.Name }}`.

Unifying would introduce ambiguity, not remove it. A constraint file's
*top-level key is the manifest kind*. If `{{ .Kind }}` were in scope
there, `Deployment:` and `{{ .Kind }}:` would be two ways to write the
same thing - and the templated form would check only the one configured kind,
silently skipping the others. That is the under-coverage failure this suite has
already hit twice. Merging would also carry two spellings of the release name
(`.Release.Name` vs `.ReleaseName`) forever.

The way to cover several kinds is to *name* them, via a kind group.

**Kind groups exist because a missing kind fails silently in one direction.**
`@workloads` is declared once in `config.yaml`. A pod may be carried by a
Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Rollout - a canary is
often a bare ReplicaSet beside the stable workload. Leaving one out breaks two
ways:

| kind missing from | symptom |
|---|---|
| a relation's `to` side | **false failure** - the port exists, on a kind nothing looked at |
| the `from` side | **silent miss** - the canary's probes are never examined |

An unknown group name is an error at startup, never an empty expansion.

**CronJob is in the group, WITH its path spelling.** Deployment, StatefulSet,
DaemonSet, ReplicaSet and Job all put the pod spec at `$.spec.template.spec`, so
one path covers them. CronJob nests it under
`$.spec.jobTemplate.spec.template.spec`, so every relation reaching into pod
internals carries **both** spellings under `paths:`.

That pairing is mandatory, and the reason is the same empty-set rule as
everywhere else: a path matching nothing on a given kind **contributes nothing
and is not an error**. That is what makes listing both spellings safe - and what
makes listing only one silently wrong rather than loudly wrong. Adding a kind
with a third pod-spec location means adding its spelling in the same change.

**`valuesFilesOnly` keeps the keys that select what renders.** It exists so a
values file is authoritative over the suite's `--set`, but `workload.kind` is
harness wiring, not a value under test. Dropping it rendered a Deployment while
the check looked for a StatefulSet. Hence `alwaysSet:` in config.yaml, declared in data.

## 9. Trade-offs

**Shelling out to `helm template` rather than using a Helm Go library.** The
dependency tree stays at one package (`gopkg.in/yaml.v3`), the rendering is
exactly what the operator's `helm` binary would do, and a helm upgrade is picked
up without a rebuild. The cost is that `helm` must be on PATH, and errors arrive
as text.

**A small JSONPath subset, not a full implementation.** `.field`, `['key']`,
`[*]`, `.*`, `[n]`, `[?(@.name=='x')]`, and `left > right` for embedded YAML.
Small enough to read in one sitting and to know its failure modes. A full
implementation would be more powerful and much harder to reason about when a
path silently matches nothing - which is the failure that matters here.

**Renders are cached, not re-run per test.** A test declaring `overrides` gets
its own render, cached on the resolved inputs, so twelve tests sharing an
override cost one `helm template` call. The cost is that the cache key must
include everything that affects the render; getting that wrong would silently
serve one test another's manifests.

---

*Recipes: `HOWTO.md`. Where to change what, and the traps: `../HANDOVER.md`.*
