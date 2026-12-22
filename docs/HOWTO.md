# How-to guide

Task-oriented recipes. For the full field reference see
`../schemacheck/README.md`; for why it works this way, `TECHNICAL_DESIGN.md`.

Every recipe here is data only - no Go, no recompile - unless it says otherwise.

---

## Running

```bash
./RUN_TESTS.sh                              # openshift, EVERY kind in context.kinds
./RUN_TESTS.sh kubernetes                   # skips the openshift-only checks
./RUN_TESTS.sh openshift StatefulSet        # collapse to one kind
./RUN_TESTS.sh openshift '' TestSuite/guardrail
```

Or directly, from `schemacheck/`:

```bash
go test -count=1                            # everything
go test -run 'TestSuite/explicit/ContainerImage' -v
go test -run TestSuite/guardrail            # one policy file's checks
go test -short                              # skip the mutation tests
go test -json                               # machine-readable
```

Use plain `go test`, **not** `go test ./...` - the package-list form buffers a
passing package's output and swallows the summary.

---

## Writing checks

### "This field must equal this value"

`tests.yaml`, a value test with the expectation inline:

```yaml
- name: MainServiceType
  kind: value
  condition: Equal
  firstElement:  { manifestKind: Service, filter: "name=my-app-service", jsonPath: $.spec.type }
  secondElement: { values: ["ClusterIP"] }
```

### "These two places in the chart must agree"

A cross test - no expected value; the chart states the same fact twice:

```yaml
- name: ServiceSelectorMatchesPodLabels
  kind: cross
  condition: Equal
  firstElement:  { manifestKind: Service,    jsonPath: $.spec.selector.app }
  secondElement: { manifestKind: Deployment, jsonPath: $.spec.template.metadata.labels.app }
```

This survives a value change, which is the point: rename the app and both sides
move together. A value test would need editing.

### "Every Deployment must satisfy this"

`standards.yaml`, written in the shape of the manifest. Every leaf becomes a
test, and each manifest of that kind is checked independently so an offender is
named:

```yaml
Deployment:
  spec:
    template:
      spec:
        containers:
        - name: "{{ .Release.Name }}"       # keyed - this container must exist
          imagePullPolicy: IfNotPresent     # equals
          image: {regex: "^nginx:.*"}       # regular expression
          securityContext:
            runAsNonRoot: true
```

Leaf forms: a scalar means equals · empty means exists-and-non-empty ·
`[a, b]` or `"a,b"` one-of · `[3-5]` numeric range · `{lt: 64Mi}` (also `gt`,
`lte`, `gte`, quantity-aware) · `{regex: "..."}` · `{ne: X}`.

### "This env var / label / annotation must be set"

Use the key/value map notation. Each key asserts **two** things: the key exists,
and its value satisfies the leaf.

```yaml
env:
  APP_ENV: production               # exists AND equals "production"
  LOG_DIR:                          # exists AND is non-empty
labels:
  app: my-app
  app.kubernetes.io/part-of:        # dotted keys are quoted automatically
annotations:
  prometheus.io/scrape: "true"
```

The existence half matters: without it, a **deleted** env var makes the value
path match nothing, which is N/A rather than a failure - and the check would
pass silently.

`labels` and `annotations` are already maps in the manifest. `env` is a list of
`{name, value}`, so it is translated; the fields that get translated are listed
in `config.yaml` `keyValueLists` (default `[env]`).

### "Every X must point at a Y that exists"

A cross-over relation, under the `relations:` key of either policy file:

```yaml
relations:
  - name: EveryRouteTargetsAService
    describe: you cannot have a Route with no Service behind it
    condition: Subset                 # every `from` value must appear in `to`
    from: { kinds: [Route],   path: $.spec.to.name }
    to:   { kinds: [Service], path: $.metadata.name }
```

When the other side can live on several kinds, use the group - **never** name a
single kind:

```yaml
    to:
      kinds: ["@workloads"]           # Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob, Rollout
      path: $.spec.template.spec.containers[*].ports[*].name
```

**Kinds whose pod spec sits elsewhere need their path spelling too.** Deployment,
StatefulSet, DaemonSet, ReplicaSet and Job all use `$.spec.template.spec`;
CronJob nests under `$.spec.jobTemplate.spec.template.spec`. List both - a path
that matches nothing on a kind contributes nothing and is not an error:

```yaml
    to:
      kinds: ["@workloads"]
      paths:
        - $.spec.template.spec.containers[*].ports[*].name
        - $.spec.jobTemplate.spec.template.spec.containers[*].ports[*].name
```

Several paths on one side are unioned:

```yaml
    from:
      kinds: ["@workloads"]
      paths:
        - $.spec.template.spec.containers[*].livenessProbe.httpGet.port
        - $.spec.template.spec.containers[*].readinessProbe.httpGet.port
```

### "This must NOT be true"

```yaml
condition: NoneOf          # none of the found values may be in the expected set
condition: NoneHasSuffix   # e.g. forbid ":latest"
condition: NotEqual
condition: Absent          # the path must match nothing
```

`NoneHasSuffix` exists because Go's RE2 has no negative lookahead, so it cannot
be written as a regex.

---

## Selecting resources

### One of several resources of the same kind

`filter` on the element:

```yaml
firstElement:
  manifestKind: Deployment
  filter: "name=my-app-worker"        # or: all (default), or <jsonPath>=<value>
  jsonPath: $.spec.replicas
```

### A resource by something other than its name

```yaml
  filter: "$.spec.type=LoadBalancer"
```

### Exclude a resource from a policy

`config.yaml` - resource level skips the whole manifest:

```yaml
standardsExclude:
  Deployment:
    - path: $.metadata.name
      value: my-app-worker
```

Element level (path contains `[*]`) prunes just the matching list elements - one
sidecar container, one port - and still checks the rest:

```yaml
guardrailsExclude:
  Deployment:
    - path: $.spec.template.spec.containers[*].name
      value: istio-proxy
      match: regex          # optional; default is exact
```

---

## How do I check every kind, when the chart deploys several?

Declare each kind in `config.yaml`, with its own paths:

```yaml
context:
  kinds:
    Deployment:  {podSpecPath: $.spec.template.spec, replicasPath: $.spec.replicas}
    StatefulSet: {podSpecPath: $.spec.template.spec, replicasPath: $.spec.replicas}
    DaemonSet:   {podSpecPath: $.spec.template.spec}   # no replicas field
```

Then write the check once, referencing the kind:

```yaml
  - name: ContainerImageTagIsPinned
    kind: value
    condition: NoneHasSuffix
    firstElement:  { manifestKind: "{{ .Kind }}", jsonPath: "{{ podContainers }}.image" }
    secondElement: { values: [':latest'] }
```

It runs once per kind, and reports once per kind:

```
+ ContainerImageTagIsPinned/DaemonSet
+ ContainerImageTagIsPinned/Deployment
+ ContainerImageTagIsPinned/StatefulSet
```

**One verdict per object is the point.** A single check spanning three workloads
can only tell you *something* is wrong. Three tell you which one.

A check that never mentions the kind — a Service or Route check — is kept
**once**, so the count does not inflate with copies of the same assertion.

### The kind cannot hold for one of them

A DaemonSet has no `spec.replicas`. Say so:

```yaml
  - name: WorkloadReplicas
    kinds: [Deployment, StatefulSet]   # a DaemonSet has no replicas field
```

Watch for the misuse: excluding a kind whose check *would* have passed looks
exactly like coverage from the outside.

### The kind only renders under a flag

```yaml
    StatefulSet:
      renderOverrides: {workload.kind: StatefulSet}
```

Most charts deploy everything in one render and need none — the kinds then share
one `helm template` call.

### Just one kind, for a moment

```bash
HELM_TEST_KIND=StatefulSet go test
```

Names carry no suffix when only one kind is declared.

### Referring to these checks in `only:` / `disabled:`

Name the check, not the copies — `ContainerImageTagIsPinned` selects all three.

## Controlling a run

### Run only a handful of checks (demo mode)

Nothing is deleted - `only:` selects which checks RUN. The rest report as
**skipped**, so the summary still accounts for every one.

```yaml
# config.yaml - as shipped: a two-check demo
only:
  - ServiceType                                  # a VALUE check
  - ServiceHealthPortMatchesCollectorHealthPort  # a CROSS-OVER check
```

```
245 checks: 5 passed, 0 failed, 240 skipped
```

Set `only: []` for the full suite; add `"standard/*"` and `"guardrail/*"` to
include the policy checks; `*` for everything.

`RUN_TESTS.sh` notices a non-empty `only:` and restricts the run to
`-run TestSuite`, because the mutation tests assert that specific checks catch
specific breakages - a narrow `only:` disables those and they would all report
`NOT CAUGHT`.

Other examples:

```yaml
only:
  - ContainerImage
  - guardrail/*             # trailing "*" is a prefix wildcard
```

Everything else reports as **skipped**, so the summary still accounts for every
check. `disabled:` is checked first and wins.

### Turn one check off

`disabled: [CheckName]` in `config.yaml`, or `enabled: false` on the test itself.

### Run an org unit's entire policy

```yaml
only: ["guardrail/*"]
```

Selects that file's per-manifest limits **and** its relations, because both are
named `guardrail/...`.

### Add a manifest kind

config.yaml's `context.kinds:` — add an entry with that kind's paths:

```yaml
context:
  kinds:
    StatefulSet:
      podSpecPath: $.spec.template.spec
      podLabelsPath: $.spec.template.metadata.labels
      replicasPath: $.spec.replicas
```

Every check written against `{{ .Kind }}` and `{{ podSpec }}` now covers it too,
reporting as `CheckName/StatefulSet`. Nothing in `tests.yaml` changes.

To run against **one** kind for a moment: `HELM_TEST_KIND=StatefulSet go test`.

### Run on kubernetes instead of openshift

`config.yaml` `platform: kubernetes`, or `HELM_TEST_PLATFORM=kubernetes`. Checks
declaring `platform: openshift` are skipped, and say so.

---

## What renders, and what only compares

Two things in `config.yaml` look alike and are opposites:

| key | role |
|---|---|
| `valuesFiles:` | what helm renders **with**. Each becomes a `helm template -f`. Name none and helm uses the chart's own `values.yaml`, as it always would. |
| `set:` (in `tests.yaml`) | also what helm renders **with** — it becomes `--set`, which beats every `-f`. Helm's own rule, and why `valuesFilesOnly` exists. |

**Neither is what a check compares against.** An expectation is written inline on
the check, in `tests.yaml`:

```yaml
secondElement: { values: ["ClusterIP"] }
```

Keeping those apart matters: `valuesFiles` and `set:` **change** the manifest,
`values:` only **reads** it. A shared expectation block sat in `config.yaml` as
`controlValues:` (and before that `defaults:`) until 2026-07-31. It was removed:
no check used it, and sitting beside the render inputs it invited exactly the
confusion this section exists to clear up.

## Checks that do not apply to your chart

The suite is a **kit**. It ships more checks than any one chart needs, and
`my-app-chart` is a **test fixture** — a chart that exists to exercise the
machinery, not a target. A chart with no Route, no embedded collector config, no
metrics Service will have checks that cannot pass.

**That is expected. Disable them.**

```yaml
# config.yaml
disabled:
  - "Route*"                # not on OpenShift
  - Collector*              # no embedded collector config
  - MetricsServicePort
```

### Disable it — do not rewrite it

The tempting move is to narrow a check until it goes green: add a `filter:`,
loosen a condition, restrict `kinds:`, add a `testRenders:` override that
conjures the missing object. Resist it.

- A check narrowed to suit one chart stops being a reusable statement of policy
  and becomes chart-specific trivia.
- Narrow it far enough and it becomes **a check that cannot fail** — the exact
  defect this suite exists to prevent, now wearing a green tick.
- A red on a chart the check does not suit is *information*. Disabling it records
  a decision; reshaping it hides one.

The honest exception is a check that is wrong **in its own terms** — a replica
check applied to a DaemonSet, which has no replicas field. That is a fact about
Kubernetes, not about your chart, and it belongs in `kinds: [Deployment,
StatefulSet]` on the check itself. The test: would the restriction still be
correct on a *different* chart? If yes, fix the check. If it is only true here,
disable it.

### What is fixture wiring

These parts of `config.yaml` describe `my-app-chart` and transfer to nothing.
Expect to replace them wholesale:

| section | why |
|---|---|
| `set:` | 45 keys of this sample's values |
| `testRenders:` | overrides like `extraWorkloads.enabled` that exist only to make the fixture produce an object |
| `standardsExclude:` / `guardrailsExclude:` | name this chart's own resources |

`standards.yaml` and `guardrails.yaml` are the opposite — house policy, worth
carrying verbatim to every chart.

## Which file holds what

**One element, one place.**

| file | holds |
|---|---|
| `tests.yaml` | **assertions only** — names, conditions, elements. Nothing about rendering |
| `config.yaml` | **the whole run** — chart, release, kinds, values files, `set:`, per-check `testRenders:`, platform, logging, `only:`/`disabled:` |
| `standards.yaml` / `guardrails.yaml` | policy per manifest kind |

If you are looking for a knob, it is in `config.yaml`.

## Two charts, one kit

**One chart per run.** `tests.yaml`, `standards.yaml` and `guardrails.yaml` all
read the *same* single render — there is no per-policy chart. With two charts,
run the suite twice:

```bash
HELM_TEST_CHART=../chart-a go test -count=1
HELM_TEST_CHART=../chart-b go test -count=1
```

or edit `chartPath:` in `config.yaml` — it is the first live setting in the file.
`./RUN_TESTS.sh --chart ../chart-b` does the same for one run. Precedence, highest first:

| | |
|---|---|
| `HELM_TEST_CHART` | env — what a build should use |
| `chartPath:` in `config.yaml` | the run-time control file |
| — | `config.yaml` is the only place it is declared |

**Check the chart line first when a result looks wrong.** Every run prints it:

```
  chart:    ../my-app-chart
  release:  my-app   platform: openshift
  245 checks: 5 passed, 0 failed, 240 skipped
```

This kit **ships a sample chart**, so a build that forgets to say which chart to
use renders the sample and reports a clean, confident, entirely irrelevant
result. Until 2026-07-31 nothing on screen contradicted it — the path appeared
only in the audit file, which is a toggle.

## Values files

All of this lives in `config.yaml`. `tests.yaml` holds assertions only.

```yaml
# config.yaml
valuesFiles:
  - dev-overlay.yaml            # THIS directory (the kit)
  - chart:ci/values-ha.yaml     # under the chart root, stated explicitly
  - /etc/ci/prod.yaml           # absolute, exactly that
```

Each becomes a `helm template -f`, applied left to right, so **the last file
wins**. `set:` becomes `--set` and beats them all.

**Each entry names exactly one place — there is no search path:**

| written | read from |
|---|---|
| `dev-overlay.yaml` | the kit directory, and nowhere else |
| `chart:ci/values-ha.yaml` | under the chart root |
| `/etc/ci/prod.yaml` | exactly that |

A fallback would mean the file actually used depends on which directories happen
to hold a matching name, so one config could render different values in two
environments and report confidently in both. If a relative name is missing from
the kit but present in the chart, the error says so and names the fix.

`chart:` follows the chart when a build relocates it. Spelling out a route like
`../my-app-chart/ci/values-ha.yaml` does not, and breaks as a confusing
"file not found".

**Declare none** and the chart's own `values.yaml` is used — or `values.yml`,
which helm would **not** load on its own. The audit names the file either way.

A missing file is reported under `WARNINGS` and skipped; if **none** of the
declared files exist the run stops.

### A check that needs different values

Per-check render settings live in `config.yaml` under `testRenders:`, keyed by
the check name:

```yaml
# config.yaml
testRenders:
  ValuesFilesDriveReplicaCount:
    valuesPath: [chart:ci/values-ha.yaml, chart:ci/values-region.yaml]
    valuesFilesOnly: true    # drop the base `set` so the files are authoritative
```

`valuesFilesOnly` keeps the keys listed in `alwaysSet:` — those select *which
object renders*, not a value under test. Per-kind copies of a check inherit the
entry, so one key covers `Name/Deployment`, `Name/StatefulSet` and the rest.

A key naming a check that does not exist is an error, not a no-op.

### A check that needs a different `--set`

```yaml
# config.yaml
testRenders:
  MetricsAndMainServiceShareSelector:
    overrides:
      metricsService.enabled: "true"
```

It gets its own render, cached on the inputs, so several tests sharing an
override cost one `helm template` call.

---

## The audit trail

```yaml
# config.yaml
audit: true
auditFile: audit.log        # default: audit.log beside the data files
```

One entry per check - name, paths, values found, condition, result - plus a
header recording chart, release, platform, workload and the values files **in
applied order**. Entries are sorted and written once, so two runs of the same
chart are byte-identical and can be diffed.

`HELM_TEST_AUDIT=1` / `=0` overrides the toggle.

Note the audit reflects **what ran**: a filtered `-run` produces a filtered
trail.

---

## In a build

```bash
helm lint "$CHART" || exit 1
cp -R charttests "$WORKSPACE/" && cd "$WORKSPACE/charttests"
HELM_TEST_CHART="$CHART" GOFLAGS=-mod=vendor GOPROXY=off go test -count=1
```

| need | do |
|---|---|
| point at the chart | `HELM_TEST_CHART`, or `chartPath:` in `config.yaml` |
| no network | `vendor/` is committed; `GOPROXY=off` |
| JUnit for the CI pane | `gotestsum --junitfile report.xml -- -count=1` |
| faster gate | `go test -short` (skips mutation tests) |
| see the helm command | `HELM_TEST_LOG_LEVEL=debug` |

**Tune the policy first, or the gate always fails.** As shipped, five checks are
deliberately red. Edit `guardrails.yaml` / `standards.yaml` to your policy, then
check `$?` - not the printed summary.

**`-count=1` is not optional.** Without it Go serves a cached result and the gate
stops testing the chart you just built.

---

## Using it on another chart

Copy the seven kit files (three `_test.go`, four `.yaml`) plus a `go.mod` next to
the chart:

```
my-app-chart/
charttests/
  suite_test.go  render_test.go  mutation_test.go
  tests.yaml  standards.yaml  guardrails.yaml  config.yaml
  go.mod
```

```go
module charttests
go 1.23
require schemacheck v0.0.0
replace schemacheck => ../path/to/schemacheck
```

`standards.yaml` and `guardrails.yaml` are the files worth sharing verbatim
across charts - every leaf becomes a test, so a new chart inherits the whole
policy without anyone writing a check. `tests.yaml` and config.yaml's `context:` are the
per-chart parts.

---

## Running only part of the package

```bash
go test                       # the checks. Mutation testing is OFF by default
go test -short                # skip mutation testing outright
go test -run TestSuite        # the checks only
HELM_TEST_MUTATIONS=1 go test -run TestMutations   # mutation tests only
```

Mutation testing is enabled with `mutationTests: true` in `config.yaml`, or
`HELM_TEST_MUTATIONS=1` for one run. With it off the roll-up says
`disabled (config)`, so a green run is never mistaken for "the checks were
validated".

Every run ends with a roll-up naming each test:

```
  RESULT BY TEST
    TestMutations    PASS   9 mutations: 9 judged, 0 not judged
    TestSuite        FAIL   245 checks: 238 passed, 7 failed, 0 skipped

  FAILED: TestSuite
  The "FAIL" and "exit status 1" below refer to THAT test.
```

Go prints one `FAIL` for the whole **package**, right after `TestSuite`'s summary.
Without the roll-up those two lines read as though the suite failed even when the
failure came from `TestMutations`. Check the roll-up, not the last line.

## Checking that the checks work

```bash
go test -run TestMutations -v       # break the chart, confirm the right checks go red
go run ./cmd/validate               # static check of tests.yaml, no render
```

Add a mutation to the table in `mutation_test.go`:

```go
{
    name: "run_as_root", file: "deployment.yaml",
    find: "runAsNonRoot: true", replace: "runAsNonRoot: false",
    breaks:   "container allowed to run as root",
    expected: []string{"ContainerRunAsNonRoot"},
},
```

`NOT CAUGHT` is the result that matters - that chart fact is unprotected.
**Mutate the chart, never the suite.**

---

## Troubleshooting

### Reading the last few lines of a run

```
  245 checks: 238 passed, 7 failed, 0 skipped
  ...
  All 245 checks ran to completion. The "FAIL" and "exit status 1"
  below are Go reporting that 5 of them failed - not an abort.
FAIL
exit status 1
FAIL    schemacheck    2.9s
```

`exit status 1` is **not** an error of its own and does **not** mean the run
stopped early. It is `go test` reporting the exit code of the test binary it
ran, and `1` is simply "finished, something failed". Nothing else prints it -
it is a Go-toolchain line, not a convention other test frameworks share.

Telling a failure from a genuine crash:

| you see | it means |
|---|---|
| `--- FAIL:` lines, the summary, then `exit status 1` | checks ran and some failed |
| `panic: ...` + a goroutine stack, then `exit status 2` | the binary died mid-run |
| `[build failed]`, no exit-status line | it never ran |

It only appears in **local-directory mode** (`go test`), which is what
`RUN_TESTS.sh` uses so the summary is not buffered away. `go test .` hides the
line but hides the summary too - that trade is why the note above exists.

`go test`'s own exit code is `1` for all three cases, so scripts should gate on
`$?`, not on parsing this line.

### Gotchas

**`only:` also constrains the mutation tests.** They assert that specific checks
catch specific breakages, so a narrow `only:` disables those checks and the
mutations report `NOT CAUGHT`. Use `-run TestSuite` alongside a narrow `only:`,
or leave `only:` empty when running mutations.

| symptom | likely cause |
|---|---|
| "matched nothing, so the assertion never ran" | the path is wrong, or the field moved. This is a failure on purpose |
| a check skips unexpectedly | wrong platform, `only:`/`disabled:`, or no manifest of that kind rendered |
| a relation skips | its `from` side gathered nothing - check the `kinds` list |
| a relation fails on a port that clearly exists | a kind is missing from the `to` side; use `@workloads` |
| the summary does not print | you ran `go test ./...`; use plain `go test` |
| the gate passes when it should fail | Go served a cached result - add `-count=1` |
| "unknown kind group" | a typo in `kinds:`; the error lists the declared groups |
| the audit file is short | the run was filtered with `-run`; the trail reflects what ran |
| `exit status 1` after a clean-looking summary | normal: checks failed. `exit status 2` + a panic is the abnormal one |
| mutations report `NOT CAUGHT` unexpectedly | a narrow `only:` disabled the checks they depend on |
