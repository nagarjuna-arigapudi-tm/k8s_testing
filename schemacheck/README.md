# schemacheck

Validate a rendered Helm chart against requirements that live **entirely in data
files**. Adding, changing, or removing a check never touches Go code and never
needs a recompile.

There are two ways to state a requirement, and four data files.

## Layout

The directory is a **kit**: the files you drop next to a chart. Everything
mechanical lives in `engine/`, so what you edit per chart is only YAML.

```
suite_test.go      the runner - runs every check as a Go subtest
render_test.go     chart-level tests for values-file precedence
mutation_test.go   mutation testing: break the chart, check the checks notice
tests.yaml         explicit, named checks - ASSERTIONS ONLY
standards.yaml     corporate policy: per-manifest constraints + relations
guardrails.yaml    org-unit policy: same two mechanisms, own limits
config.yaml        EVERYTHING about the run: chartPath, context (release +
                   kinds), valuesFiles, set/alwaysSet, testRenders,
                   mutationTests, platform, logging, audit, only/disabled
engine/            the implementation. Nothing chart-specific. Rarely touched.
cmd/validate/      static validation of tests.yaml, no render
```

**One element, one place.** `tests.yaml` says WHAT to assert; `config.yaml` says
HOW the run happens. Nothing is declared twice:

| looking for | it is in |
|---|---|
| which chart | `config.yaml` `chartPath:` |
| release name, manifest kinds | `config.yaml` `context:` |
| values files | `config.yaml` `valuesFiles:` / `valuesFilesOnly:` |
| `--set` for the base render | `config.yaml` `set:` / `alwaysSet:` |
| a single check's own render | `config.yaml` `testRenders:` |
| mutation testing on/off | `config.yaml` `mutationTests:` |
| which checks run | `config.yaml` `only:` / `disabled:` |
| the checks themselves | `tests.yaml` |

Data files resolve against the **working directory**, which `go test` sets to
the package being tested — so the kit finds its own YAML wherever it lives.
`HELM_TEST_KIT` overrides the directory; each file also has its own env override.

## Using it on another chart

Copy the 7 kit files (3 `_test.go` + 4 `.yaml`) plus a `go.mod` next to the
chart, point `chartPath:` in `config.yaml` at it, and edit the YAML:

```
my-app-chart/
charttests/          <- the kit
  suite_test.go  render_test.go  mutation_test.go
  tests.yaml  standards.yaml  guardrails.yaml  config.yaml
  go.mod
```

```go
// charttests/go.mod
module charttests

go 1.23

require schemacheck v0.0.0

replace schemacheck => ../path/to/schemacheck   // or a module proxy / git tag
```

```bash
cd charttests && go test
```

**What is shared and what is per-chart:**

| file | per chart? |
|---|---|
| `standards.yaml`, `guardrails.yaml` | **shared verbatim.** House conventions and hard limits; every leaf becomes a check automatically, so a new chart inherits the whole policy without writing one |
| `config.yaml` | **per chart.** `chartPath:`, `context:` (release + kinds), `valuesFiles:`, `set:`, `testRenders:` — everything the run depends on |
| `tests.yaml` | per chart, though most checks port across unchanged |
| `*_test.go` | shared verbatim — never edited |

Start a new chart by editing `config.yaml` alone: point `chartPath:` at it, set
`context.releaseName` and the `kinds:` it deploys. The first run tells you what
does not fit.

## As a build step, after `helm lint`

`helm lint` checks that a chart is well-formed. This checks that what it
*renders* is correct — complementary, and it runs in the same place. Copy this
whole directory into the build workspace and run it:

```bash
helm lint "$CHART" || exit 1

cp -R charttests "$WORKSPACE/"
cd "$WORKSPACE/charttests"
HELM_TEST_CHART="$CHART" go test -count=1
```

Both exit non-zero on failure, so `&&` chains them into one gate.

**Four things that matter in a build, in order of how badly they bite:**

**1. Tune the policy, or the gate always fails.** As shipped, 7 checks are
deliberately red — 4 guardrails encoding limits the sample chart violates on
purpose, plus one real chart defect reported against each of the 3 kinds it
affects. That is a *demo* of enforcement working.
For a real gate, edit `guardrails.yaml` and `standards.yaml` to your policy so a
compliant chart exits 0. Verify with `echo $?`, not by reading the summary: 0
failures is what you want to see.

**2. `HELM_TEST_CHART` points at the chart** wherever the build checked it out,
overriding `chartPath:` in `config.yaml`. Values files that live *inside* the
chart must be written `chart:ci/values-ha.yaml`, not
`../my-app-chart/ci/values-ha.yaml` — the `chart:` prefix follows the chart, a
relative path does not, and a bare relative name is read from the kit directory
only, so it fails as a confusing "file not found" rather than an obvious wiring
error.

**3. Vendor for a hermetic build.** `vendor/` is committed, so:

```bash
GOFLAGS=-mod=vendor GOPROXY=off go test -count=1
```

works with no network. The only dependency is `gopkg.in/yaml.v3`.

**4. `helm` and a Go toolchain must be on PATH** in the build image. `helm` is
shelled out to; there is no Go Helm library in the dependency tree.

Useful extras:

| want | do |
|---|---|
| JUnit for the CI test pane | `gotestsum --junitfile report.xml -- -count=1` |
| skip mutation tests (faster gate) | `go test -short` |
| see what was rendered | `HELM_TEST_LOG_LEVEL=debug` |
| a trail of what every check compared | `HELM_TEST_AUDIT=1` |
| the policy checks only | `go test -run 'TestSuite/(standard\|guardrail)'` |
| fail on the first problem | `go test -failfast` |

`-count=1` is not optional: without it Go serves a cached result and the gate
stops testing the chart you just built.

Run everything:

```
go test
```

Use plain `go test`, not `go test ./...`: the package-list form BUFFERS a passing
package's output, which swallows the run summary and any WARNING lines.

Expected result: **245 checks: 238 passed, 7 failed, 0 skipped**. Every red is
deliberate - `CredentialsPathIsMounted` is a real defect in the sample chart, and
the 4 guardrails encode limits the chart violates on purpose. A fully green run
would mean something stopped being checked.

Validate the test file without rendering or running:

```
go run ./cmd/validate            # or: go run ./cmd/validate path/to/tests.yaml
```

---

## 1. Explicit tests - `tests.yaml`

Each test names two *elements* and a *condition*.

| kind    | first element        | second element                 |
|---------|----------------------|--------------------------------|
| `cross` | a location in chart  | another location in the chart  |
| `value` | a location in chart  | `values: [...]` written inline |

`tests.yaml` holds **assertions only** — no chart, no release, no values files,
no `set:`. All of that is in `config.yaml`.

```yaml
tests:
  - name: RouteTargetsMainService
    kind: cross
    condition: Equal
    firstElement:  { manifestKind: Route,   filter: "name=my-app-route",   jsonPath: "$.spec.to.name" }
    secondElement: { manifestKind: Service, filter: "name=my-app-service", jsonPath: "$.metadata.name" }

  - name: MainServiceTypeIsClusterIP
    kind: value
    condition: Equal
    firstElement:  { manifestKind: Service, filter: "name=my-app-service", jsonPath: "$.spec.type" }
    secondElement: { values: ["ClusterIP"] }

  # Written once, expanded across context.kinds - see "Testing several
  # manifest kinds". Reports as ContainerImageTagIsPinned/StatefulSet etc.
  - name: ContainerImageTagIsPinned
    kind: value
    condition: NoneHasSuffix
    firstElement:  { manifestKind: "{{ .Kind }}", jsonPath: "{{ podContainers }}.image" }
    secondElement: { values: [":latest"] }
```

**Render fields**

- `releaseName`, `chartPath` - required. `chartPath` is relative to `tests.yaml`.
- `valuesPath` - one values file or a list of them.
- `valuesFiles` - the original name for the same thing; still supported.
- `set` - `--set` overrides applied to every test.
- `alwaysSet` - the `set` keys that survive a test's `valuesFilesOnly`. Use it
  for keys that select WHICH object renders (`workload.kind`), never for values
  under test.

**Per-test fields**

| field | effect |
|---|---|
| `platform:` | `openshift` / `kubernetes`; the test is skipped on the other |
| `overrides:` | extra `--set` for this test - it gets its **own** cached render |
| `valuesPath:` | extra `-f` for this test, applied after the suite's |
| `valuesFilesOnly:` | drop the suite's `set` so the values files are authoritative (except `alwaysSet`) |
| `allowMissing:` | a path matching nothing skips instead of failing |
| `enabled: false` | off |

A test that sets `overrides`, `valuesPath` or `valuesFilesOnly` needs the chart
rendered again. Those renders are cached on their resolved inputs, so twelve
tests sharing one override cost one `helm template` call, not twelve.

**A path that matches nothing FAILS.** That is the whole point: a check whose
path has quietly stopped existing is the regression this suite exists to catch,
so it is never reported as a pass. Opt out per test with `allowMissing: true`
only when the element is genuinely optional.

**tests.yaml is a Go template**, expanded against config.yaml's `context:` before parsing.
Checks say `{{ .Kind }}` and `{{ podSpec }}` instead of `Deployment`
and `$.spec.template.spec`, so changing `workload.kind` in config.yaml's `context:` runs
the whole suite against a StatefulSet or DaemonSet without touching a check.

Values-file rules, all of them helm's own:

| rule | effect |
|---|---|
| one `-f` per file, in declaration order | **the last file wins** |
| `set` becomes `--set` | beats every values file |
| both keys present | `valuesFiles` applied first, `valuesPath` last |

Either key accepts a scalar or a list, so `valuesPath: ./Values` and
`valuesPath: [./Values]` are the same. Relative paths resolve against the
*suite file*, not the working directory, so the data file stays portable. If the
path as written is not a readable file, `.yaml` and then `.yml` are appended
before giving up - that is what lets `./Values` find `Values.yaml`. An exact
match always wins, so the fallback can never shadow a file that exists.

**Missing values files.** Existence is checked before helm is invoked:

| situation | what happens |
|---|---|
| some declared files missing | each is named under `WARNINGS` in the summary and skipped; the render proceeds with the rest, in order |
| every declared file missing | the run **stops** - rendering the chart's own defaults instead would test something nobody asked for and report it green |
| no values files declared | normal: render the chart defaults |

```
--------------------------------------------------------------------
  1 checks: 1 passed, 0 failed, 0 skipped

  WARNINGS (1):
    ! values file "./Gone" not found (tried: ...) - skipping it, rendering with the remaining 2 values file(s)
```

`go run ./cmd/validate` applies the same rules without rendering: missing files
are warnings on stderr, all-missing is an error and exit 1.

**Element fields**

- `manifestKind` - Deployment / Service / Route / ConfigMap / ...
- `filter` - which resources of that kind take part. `all` (default),
  `name=<value>`, or `<jsonPath>=<value>`. This is how a chart that renders
  **several resources of the same kind** (two Deployments, two Services) is
  disambiguated.
- `jsonPath` - the location. Subset supported: `.field`, `['key']`, `[*]`,
  `[n]`, `.*` (every map value or list element), `[?(@.name=='x')]`, and
  `left > right` to descend into config embedded in a ConfigMap
  (`$.data['config.yaml'] > $.receivers...`).
- `extract` *(optional)* - `portFromEndpoint`, `imageTag`, or `dirname`.
- second element of a value test: `values: [...]`, the expectation written
  inline beside the path it applies to. There is one way to state it.

**Conditions** - `Equal`, `NotEqual`, `Subset` (one-of), `Superset`, `NoneOf`,
`RegEX`, `Range`, `Exists`, `Absent`, `LessThan`, `LessOrEqual`, `GreaterThan`,
`GreaterOrEqual`, `EachUnder` (path containment), `NoneHasSuffix`,
`QuantityAtMost` (pairwise), `QuantityRange`, `Unique`.

`Exists`, `Absent` and `Unique` are properties of the first element alone, so
they need no second element. `Exists` also rejects present-but-empty.

**Selecting which checks run** — `config.yaml`:

```yaml
only:                 # WHITELIST: when non-empty, nothing else runs
  - ContainerImage
  - guardrail/*       # trailing "*" is a prefix wildcard
disabled: []          # blacklist; checked first, so deny beats allow
```

`only:` is how you run a handful without listing the hundred you do not want;
`disabled:` is how you turn a few off. Everything not selected reports as
**skipped**, so the summary still accounts for every check. A single test can
also be turned off in place with `enabled: false`.

### Testing several manifest kinds

Charts do not deploy one workload kind. Declare each kind in `config.yaml` under
`context.kinds:`, with its own paths:

```yaml
context:
  kinds:
    Deployment:  {podSpecPath: $.spec.template.spec, replicasPath: $.spec.replicas}
    StatefulSet: {podSpecPath: $.spec.template.spec, replicasPath: $.spec.replicas}
    DaemonSet:   {podSpecPath: $.spec.template.spec}   # no replicas field
```

This is the same shape `standards.yaml` and `guardrails.yaml` already use - keyed
by kind - and for the same reason: **the paths differ per kind**, so they travel
with it. A CronJob keeps its pod spec under `jobTemplate`; a DaemonSet has no
replicas at all.

A check that references the kind is written ONCE and expanded per kind:

```yaml
  - name: ContainerImageTagIsPinned
    kind: value
    condition: NoneHasSuffix
    firstElement: { manifestKind: "{{ .Kind }}", jsonPath: "{{ containerField \"image\" }}" }
    secondElement: { values: [":latest"] }
```

and reports once per kind:

```
+ ContainerImageTagIsPinned/DaemonSet
+ ContainerImageTagIsPinned/Deployment
+ ContainerImageTagIsPinned/StatefulSet
```

**That per-kind verdict is the point.** One check covering three objects can only
tell you that *something* is wrong; three checks tell you the StatefulSet is.

| behaviour | why |
|---|---|
| a check that never mentions the kind is kept **once**, unsuffixed | a Service check does not become three assertions by existing alongside three workloads |
| naming a check in `only:`/`disabled:` selects **all** its per-kind copies | so an existing config entry keeps working |
| kinds are processed in **sorted** order | two runs of the same chart produce byte-identical audit trails |

**Available in the template**

| written | expands to |
|---|---|
| `{{ .Kind }}` | `StatefulSet` — *this* expansion's kind |
| `{{ .ResourceName }}` | `my-app-statefulset` (release + `-` + lower kind) |
| `{{ podSpec }}` / `{{ podLabels }}` / `{{ podContainers }}` | that kind's paths |
| `{{ replicas }}` | that kind's replicas path (empty where there is none) |
| `{{ containerField "image" }}`, `{{ envValue "APP_ENV" }}` | container paths |

#### Pinning a check to ONE kind

When a check is about one specific workload — a collector config only the
Deployment consumes — restrict the expansion:

```yaml
  - name: CollectorReceiverPortIsAContainerPort
    kinds: [Deployment]          # <- this is what pins it
    secondElement:
      manifestKind: "{{ .Kind }}"
      jsonPath: "{{ podSpec }}.containers[*].ports[*].containerPort"
```

**Do not pin it by hardcoding `manifestKind: Deployment` and leaving
`{{ podSpec }}`.** That does not pin anything: the check still references the
kind *through* `podSpec`, so it is still expanded once per kind, and every copy
points at the Deployment with a **different kind's path**. A CronJob copy asks
for `$.spec.jobTemplate...` on a Deployment, matches nothing, and fails — a red
that reads as a chart defect when the chart is fine. With every kind sharing one
`podSpecPath` the two forms happen to agree, which is why this survives review
until someone adds a CronJob. See `engine/pin_test.go`.

Hardcoding `manifestKind:` is right when the element does not reference the kind
at all — `manifestKind: StatefulSet` with a literal `$.spec.replicas`, as
`CacheStatefulSetReplicas` does.

#### Excluding a kind a check cannot hold for

A DaemonSet has no `spec.replicas`. Say so, rather than letting the check fail
there:

```yaml
  - name: WorkloadReplicas
    kinds: [Deployment, StatefulSet]   # a DaemonSet has no replicas field
```

Excluding a kind whose check *would* have held is the misuse to watch for — from
the outside it is indistinguishable from coverage.

#### Making a kind render

`renderOverrides` on a kind is what must be `--set` for that kind to appear:

```yaml
    StatefulSet:
      renderOverrides: {workload.kind: StatefulSet}
```

Most charts deploy everything in one render and need none — the kinds then share
a single `helm template` call. It exists for charts where the kind is itself a
value. Kind-independent checks never inherit it, so they do not force extra
renders.

#### One kind at a time

```bash
HELM_TEST_KIND=StatefulSet go test    # collapses the run to that kind
```

With one kind declared there is nothing to disambiguate, so names carry no
suffix.

---

## 2. Dynamic cross-over checks - the `relations:` key

There are only **two policy files**, and each carries **both** mechanisms:
`standards.yaml` for corporate policy, `guardrails.yaml` for an org unit's. Under
a reserved `relations:` key, either file states cross-over checks — relations
**between sets gathered across the whole render**, where neither side belongs to
a single manifest.

`relations` is lowercase on purpose: every other top-level key is a Kubernetes
kind, and kinds are PascalCase, so it cannot be mistaken for one.

```yaml
# standards.yaml
Deployment:
  spec:
    replicas: [3-5]          # per-manifest constraint

relations:                   # cross-over checks, same file
- name: EveryRouteTargetsAService
  describe: you cannot have a Route with no Service behind it
  condition: Subset            # every `from` value must appear in `to`
  from:
    kinds: [Route]
    path: $.spec.to.name
  to:
    kinds: [Service]
    path: $.metadata.name

- name: ServicePortsResolveToContainerPorts
  condition: Subset
  from:
    kinds: [Service]
    path: $.spec.ports[*].targetPort
  to:
    kinds: [Deployment, StatefulSet, DaemonSet]     # UNIONED
    path: $.spec.template.spec.containers[*].ports[*].name
```

A relation runs as **`<source>/<name>`** — `standard/EveryRouteTargetsAService`
from `standards.yaml`, `guardrail/...` from `guardrails.yaml`. Per-manifest
constraints from the same file are `<source>/<Kind>/<path>`, so the two never
collide: a relation name has no Kind segment.

That naming is what makes the split work. An org unit runs its **entire** policy,
limits and relations together:

```yaml
only: ["guardrail/*"]
```

Use `paths:` for several paths on one side (liveness + readiness), `filter:` to
narrow a kind, `extract:` to transform.

**`@workloads` is a kind group**, declared once in `config.yaml`:

```yaml
kindGroups:
  workloads: [Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, Rollout]
```

A pod may be carried by any of those, and one chart can use several at once — a
**canary as a bare ReplicaSet**, or a second Deployment, beside the stable
workload. The list lives in one place because leaving a kind out breaks in
**both** directions:

| kind missing from | symptom |
|---|---|
| a relation's `to` side | **false failure** — the port does exist, on a kind nothing looked at |
| the `from` side | **silent miss** — the canary's probes are never examined; the relation reports skipped or passed |

An unknown group name is an error at startup, not an empty expansion — a typo
would otherwise narrow a relation to no kinds at all. Groups and literal kinds
mix (`kinds: ["@workloads", "Route"]`), and duplicates collapse.

**CronJob is deliberately not in the group.** Its pod spec nests under
`$.spec.jobTemplate.spec.template.spec`, so adding the kind without that path
spelling would gather nothing from it — the silent-miss case wearing a coat. If
you run CronJobs, add the kind **and** the second path via `paths:`.

**Skip vs fail**, which is the part worth getting right:

| situation | result |
|---|---|
| no manifests of any `from` kind, or `from` matched nothing | **SKIP** — "every Route targets a Service" is not violated by having no Routes |
| `from` has values, `to` has none | **FAIL** — this is the case a vacuous `Subset` would call a pass |
| otherwise | the condition decides |

The audit shows the **list of contributors**, not only the set they add up to:

```
check=relation/EveryRouteTargetsAService kind=relation condition=Subset result=PASS
    first  Route:$.spec.to.name -> [my-app-service]
    second Service:$.metadata.name -> [my-app-service]
    sources from (1 manifest(s) of Route):
              Route/my-app-route -> [my-app-service]
            to (1 manifest(s) of Service):
              Service/my-app-service -> [my-app-service]
```

---

## 3. Dynamic tests - `standards.yaml` / `guardrails.yaml`

These files are written in the **shape of the manifest**. Every leaf becomes a
dynamic test that checks **every manifest of that kind** complies (each manifest
independently, so a single offender is named). `standards` and `guardrails` are
identical in mechanism - keep hard security/safety limits in guardrails and
softer conventions in standards.

**Key/value fields** — `env`, and anything already map-shaped like `labels` and
`annotations` — are written as a map, which is how you actually think about them:

```yaml
labels:
  app: my-app                       # must exist AND equal "my-app"
  version:                          # must exist AND be non-empty
  app.kubernetes.io/part-of: platform
annotations:
  prometheus.io/scrape: "true"      # must exist AND equal "true"
  prometheus.io/port:               # must exist AND be non-empty
env:
  APP_ENV: production               # must exist AND equal "production"
  LOG_DIR:                          # must exist AND be non-empty
```

Each key generates **two** tests: the element must exist, and its value must
satisfy the leaf. The existence half matters — without it, a *deleted* env var
would make the value path match nothing, which is treated as N/A rather than a
failure, and the check would pass silently.

**`labels` and `annotations` are already maps** in the real manifest, so the
notation is simply their natural shape — nothing is translated, and keys
containing `.` or `/` are bracket-quoted in the generated path automatically
(`labels['app.kubernetes.io/part-of']`).

**`env` is a list of `{name, value}` objects**, so it *is* translated, to
`env[?(@.name=='APP_ENV')].value`. Which fields get that treatment is data, not
code: `keyValueLists:` in `config.yaml`, defaulting to `[env]`. Labels and
annotations need nothing there.

The manifest-shaped list form still works and means the same thing.

```yaml
Deployment:
  spec:
    replicas: [3-5]                       # numeric range
    template:
      metadata:
        labels:
          app:                            # (empty) -> must exist
        annotations:
          prometheus.io/scrape: "true"    # equals
      spec:
        containers:
        - name: "{{ .Release.Name }}"     # keyed element: must exist
          image: {regex: "^nginx:.*"}     # regular expression
          ports:
          - name: http,https              # one-of (comma list)
            containerPort: [4000-7000]     # range
          env:
          - name: APP_ENV                 # keyed: env var must exist ...
            value: production             # ... with this value
          resources:
            requests:
              memory: {lt: "64Mi"}        # quantity less-than
              cpu:    {lt: "250m"}
            limits:
              cpu: "500m"                 # equals
          securityContext:
            allowPrivilegeEscalation: false
            runAsNonRoot: true
```

### Leaf grammar

| leaf                     | meaning                                   |
|--------------------------|-------------------------------------------|
| `scalar`                 | **equals**                                |
| `{{ ... }}`              | render (`{{ .Release.Name }}`) then equal |
| *(empty / null)*         | **exists** - key must be present          |
| `[a, b]` or `"a,b"`      | **one-of** - actual must be one of these  |
| `[LO-HI]` or `"LO-HI"`   | **range** - numeric, actual within bounds |
| `{lt: X}`                | quantity less-than (also `gt`,`lte`,`gte`)|
| `{range: [LO,HI]}`       | range                                     |
| `{oneof: [...]}`         | one-of                                    |
| `{regex: "..."}`         | regular expression                        |
| `{ne: X}`                | not-equal                                 |

*Quantities* (`64Mi`, `250m`, `1Gi`) are parsed for `lt/lte/gt/gte`. More
relations can be added by extending one map (`opKeys` in `constraints.go`).

### Lists: keyed vs. across-all

- An element whose **`name` is a plain scalar** is **keyed**: the name becomes a
  selector `[?(@.name=='X')]`, the element must exist, and its other fields are
  checked at that element. This is how **env vars, and a specific container or
  port**, are addressed. `name` alone -> "key present"; `name` + `value` ->
  "key present with that value".
- An element whose `name` is itself a set (`name: [http, https]`) is checked
  **across all** elements (`[*]`): *every* port name must be one-of the set.

### When a field is absent

A manifest that does not have the leaf's path is treated as **not applicable**
for that constraint (skipped) - unless the constraint is `exists`, which then
fails. Use an empty leaf to *require* presence.

---

## 3. Dynamic-test naming convention

Every generated test has a stable, unique, readable name:

```
<source>/<Kind>/<path-label>
```

- `source` - `standard` or `guardrail`
- `Kind` - the Kubernetes kind
- `path-label` - the path, compacted: `$.` dropped, `['k']`->`.k`,
  `[?(@.name=='X')]`->`(X)`, `[*]`->`[]`, `/` and spaces -> `_`

Examples:

```
guardrail/Deployment/spec.replicas
guardrail/Deployment/spec.template.spec.containers(my-app).resources.requests.memory
standard/Deployment/spec.template.spec.containers[].ports[].name
standard/Deployment/spec.template.spec.containers(my-app).env(APP_ENV).value
```

Because the name derives only from `(source, kind, path)` it is stable across
runs. Use it with `go test -run 'TestSuite/guardrail/Deployment'` or to disable
a generated test under `disabled:` in `config.yaml`.

---

## 4. config.yaml - disabling and exclusions

```yaml
disabled:
  - RouteTargetsMainService                    # by explicit or dynamic name

standardsExclude:
  Deployment:
    - path: $.metadata.name                    # resource-level: skip whole manifest
      value: my-app-worker
guardrailsExclude:
  Deployment:
    - $.metadata.name=my-app-worker            # "path=value" shorthand
    - path: $.spec.template.spec.containers[*].name   # element-level
      value: "^init-"                          # regex: prune every init sidecar
      match: regex
```

An exclusion names a **path** and a **value**. The value is matched exactly by
default, or as a regular expression with `match: regex` (shorthand `path=~regex`)
- so `^init-` skips every init sidecar, and `.*-worker$` every worker. A bad
regex or unknown match mode fails the run at config validation.

There are two granularities, chosen by whether the path traverses a list:

- **Resource-level** (no `[*]`): any resource where the path resolves to the
  value is skipped entirely for that constraint file. Because the path is
  configurable you disambiguate at whatever level identifies the resource
  (`metadata.name`, a label, an annotation), not a fixed field.
- **Element-level** (contains `[*]`): only the matching **list elements** (a
  sidecar container, a particular port) are pruned; the rest of the resource is
  still checked. The path is split at its last `[*]` - before it is the list,
  after it is the field that identifies the element. Pruning runs on a deep copy,
  so the shared render is never mutated.

---

## Not every check applies to every chart

`my-app-chart` is a **test fixture**, not a target. The kit ships more checks
than any one chart needs — a chart with no Route or no collector ConfigMap will
have checks that cannot pass. **Disable them in `config.yaml` `disabled:`; do not
reshape them to fit.** A check narrowed until it goes green stops being reusable
policy, and narrowed far enough becomes a check that cannot fail. See
[docs/HOWTO.md](../docs/HOWTO.md) — *Checks that do not apply to your chart*.

## Which chart is under test

One chart per run — `tests.yaml`, `standards.yaml` and `guardrails.yaml` share a
single render. `HELM_TEST_CHART` > `config.yaml` `chartPath:` >
`chartPath:` in `config.yaml`. The resolved chart is printed in every run
summary; check it first when a result looks wrong.

## Where values files are read from

Each entry in `valuesFiles:` names **exactly one place** — there is no search
path:

| written | read from |
|---|---|
| `dev.yaml` | the kit directory, and nowhere else |
| `/etc/ci/prod.yaml` | exactly that |
| `chart:ci/values-ha.yaml` | under the chart root, stated explicitly |

Declare none and the chart's own `values.yaml` is used — or `values.yml`, which
helm would **not** load on its own. The audit names the file either way.

## Files

| file              | role                                                   |
|-------------------|--------------------------------------------------------|
| `schema.go`       | explicit-test schema + validation                      |
| `constraints.go`  | manifest-shaped constraint parser (the leaf grammar)   |
| `jsonpath.go`     | the JSONPath subset evaluator                          |
| `render.go`       | `helm template` + multi-doc parse + `Select`/filter    |
| `conditions.go`   | the comparison engine                                  |
| `quantity.go`     | Kubernetes quantity parsing                            |
| `defaults.go`     | defaults lookup                                        |
| `dynamic.go`      | generate + run dynamic tests; the naming convention    |
| `config.go`       | disabling + resource exclusions                        |
| `runner.go`       | evaluate one explicit test                             |
| `schema_test.go`  | the `go test` entry point + summary                    |
| `cmd/validate`    | schema validator CLI                                   |

Environment overrides: `HELM_TEST_SUITE`, `HELM_TEST_DEFAULTS`,
`HELM_TEST_STANDARDS`, `HELM_TEST_GUARDRAILS`, `HELM_TEST_CONFIG`.

---

## 6. Platform and logging - `config.yaml`

```yaml
platform: openshift    # or kubernetes. HELM_TEST_PLATFORM overrides.
logLevel: warn         # silent | error | warn | info | debug. HELM_TEST_LOG_LEVEL overrides.
```

`platform` selects which checks run: a test with `platform:` runs only on that
platform and is skipped on the other; a test without one runs on both. An
unrecognised value is rejected at startup rather than silently skipping every
scoped test.

`logLevel` controls how much the suite says about what it did:

| level | adds |
|---|---|
| `silent` | nothing but Go's own test results |
| `error` | render failures |
| `warn` | values files that were missing and skipped *(default)* |
| `info` | one line per helm render, with the manifest count |
| `debug` | the full helm command line for every render |

The per-check audit trail is separate — see below.

### The audit trail - `audit: true`

A green run tells you every check passed. It does not tell you *what was
compared*. Turn the audit on and every check writes an entry:

```yaml
# config.yaml
audit: true
# auditFile: audit.log     # default: audit.log in this directory
```

It is a **toggle, not a log level** - you never have to make the logs noisy to
get a trail, or give up the trail to quieten them. `HELM_TEST_AUDIT=1` / `=0`
overrides it, `HELM_TEST_AUDIT_FILE` sets the path.

```
======================================================================
helm chart audit trail
  suite:    tests.yaml
  chart:    ../my-app-chart
  release:  my-app
  platform: openshift
  workload: Deployment
  values files applied in order (last wins):
    1. /src/my-app-chart/ci/values-ha.yaml
    2. /src/my-app-chart/ci/values-region.yaml
    !  MISSING, skipped: values file "./overlay.yaml" not found (tried: ...)
======================================================================

check=ContainerImageTagIsPinned kind=value condition=NoneHasSuffix result=PASS
    first  Deployment:$.spec.template.spec.containers[*].image -> [nginx:1.24.0]
    second expected (inline) -> [:latest]

check=CPURequestWithinLimit kind=cross condition=QuantityAtMost result=PASS
    first  Deployment:$.spec.template.spec.containers[*].resources.requests.cpu -> [250m]
    second Deployment:$.spec.template.spec.containers[*].resources.limits.cpu -> [500m]

check=guardrail/Deployment/spec.replicas kind=guardrail condition=Range 3-5 result=FAIL
    first  Deployment:$.spec.replicas -> [my-app-deployment=[2]]
    second constraint -> [3, 5]
    reason requires Range 3-5
           my-app-deployment: value 2 is outside [3, 5] (found [2])

======================================================================
245 checks audited: 238 passed, 7 failed, 0 skipped
======================================================================
```

| field | is |
|---|---|
| `check=` | the test name |
| `first` / `second` | the locations asked for - kind, filter, jsonPath, extract - and the values found there |
| `condition=` | how the two sides had to relate |
| `result=` | `PASS` / `FAIL` / `SKIP`, plus a `reason` when it is not a pass |
| `render` | present only when this check rendered with different inputs from the header's - its own values files and/or `overrides` |

**The values files are recorded in the order they were applied**, because with
several `-f` files the last one wins, so the order is what decides the values a
check saw. A file that was declared but not found is listed as
`MISSING, skipped` - the run carries on without it, and a trail showing only the
*declared* list would misstate what actually happened.

Most checks share the suite-wide render shown in the header. One that declares
`overrides`, its own `valuesPath` or `valuesFilesOnly` gets a `render` block of
its own:

```
check=ValuesFilesDriveReplicaCount kind=value condition=Equal result=PASS
    first  Deployment:$.spec.replicas -> [6]
    second expected (inline) -> [6]
    render values files applied in order (last wins):
             1. /src/my-app-chart/ci/values-ha.yaml
             2. /src/my-app-chart/ci/values-region.yaml
           valuesFilesOnly: suite-wide `set` dropped
```

**Parallelism does not scatter it.** Each entry is built while its check runs and
handed over in one piece when the check finishes, so an entry is never split by
another check running alongside it. Entries are then sorted by name and written
once at the end, so the file is **identical between runs** of the same chart -
two audit files can be diffed directly, and a change in the diff is a change in
the chart, not in scheduling.

Archive the file with the build and you can show later that the chart you
shipped really was checked against the expected image tag, and what that tag was
on the day.

Note: a dynamic (standards/guardrails) entry shows one value set *per manifest*
(`my-app-deployment=[2]`), since one dynamic check covers every manifest of its
kind. With audit off, entries are not built at all.

Warnings are exempt from Go's output buffering - they are reprinted in the run
summary under `WARNINGS (n):`. For `info` and `debug` you need plain `go test`
(no package argument) or `-v`.
