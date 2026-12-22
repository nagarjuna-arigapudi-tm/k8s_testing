# helmStaticTests

Static validation of a rendered Helm chart, driven entirely by data files.
This is the refactor of `../schemacheck`: same engine ideas, same standards /
guardrails mechanism, but a stricter separation of concerns and **no template
expansion, no generic parameters, no kind machinery**.

```bash
./RUN_TESTS.sh              # everything; expected on the sample chart:
                            # 245 checks: 238 passed, 7 failed, 0 skipped
./RUN_TESTS.sh kubernetes   # skips the openshift-only checks
./RUN_TESTS.sh openshift 'TestSuite/explicit/Ss_.*'   # StatefulSet checks only
```

The 7 reds are deliberate: the three `*_CredentialsPathIsMounted` copies flag a
real defect in the sample chart, and 4 guardrails encode limits the sample
violates on purpose. A fully green run means something stopped being checked.

## The two files

| file | contains | contains NOTHING else |
|---|---|---|
| `config.yml` | configuration only: chart, release, platform, base `--set`, manifest aliases, path parameters, named values files, named renders, only/disabled, excludes | no tests, no assertions |
| `tests.yml` | tests only: `BaseLineValues` + the test list | no paths to files, no helm inputs |

`standards.yaml` / `guardrails.yaml` are carried over unchanged from
schemacheck - the manifest-shaped constraint mechanism was kept as is.

## Test types

**value** - one location in the rendered chart against a value supplied in
`BaseLineValues`. The first parameter is the chart location, the second is a
baseline reference:

```yaml
  - name: Dp_ContainerPortNumbers
    type: value
    condition: Equal
    first:
      manifest: deployment1
      path: '${Dp_podSpecPath}.containers[*].ports[*].containerPort'
    second: baseline.containerPortNumbers
```

**cross** - two locations in the rendered chart that must relate; the two sides
may live in different manifest kinds (a Route against a Service, say):

```yaml
  - name: RouteTargetsRenderedService
    type: cross
    condition: Equal
    first:  {manifest: route1,   path: '$.spec.to.name'}
    second: {manifest: service1, path: '$.metadata.name'}
```

Conditions are unchanged from schemacheck (Equal, Subset, Range, RegEX,
Exists, Unique, EachUnder, QuantityAtMost, ...). `Exists` / `Absent` /
`Unique` are properties of `first` alone and take no `second`.

## BaseLineValues

Every supplied value sits in ONE section at the top of `tests.yml`, referenced
from tests as `baseline.<key>`. Keys come in two forms:

```yaml
BaseLineValues:
  # json-path-shaped: the key IS the path it represents, alias first
  deployment1.metadata.name: 'my-app-deployment'

  # shortcut: the represented path is stated in the "# =" comment beside it
  # = deployment1.spec.template.spec.containers.ports.containerPort
  # = statefulset1.spec.template.spec.containers.ports.containerPort
  # = daemonset1.spec.template.spec.containers.ports.containerPort
  containerPortNumbers: ['8080', '8081']
```

A shortcut is how one supplied value serves several tests: the three per-kind
port checks above all say `second: baseline.containerPortNumbers`. Nested maps
also work and flatten to the same dotted keys (`deployment1: {spec: {replicas:
'2'}}` ≡ `deployment1.spec.replicas: '2'`), so path-shaped entries can be
written either way.

## Manifest aliases - multiple manifests of one kind

`config.yml` declares an alias per rendered object, pinning kind AND
`metadata.name`:

```yaml
manifests:
  deployment1: {kind: Deployment, name: my-app-deployment}   # primary app
  deployment2: {kind: Deployment, name: my-app-worker}       # auxiliary worker
```

Two Deployments never blur together: `deployment1` and `deployment2` are
distinct in tests and in baseline keys, and the difference can sit at element
level (`deployment1.spec.template.spec.containers.ports.containerPort` vs the
same path under `deployment2`). Tests carry no filters.

## Path parameters - specific, never generic

There is no `podSpecPath` and no `kinds:` expansion. Each kind owns its own
parameters, declared in `config.yml` and referenced as `${name}`:

```
Dp_podSpecPath  Dp_podLabelsPath  Dp_replicasPath      Deployment
Ss_podSpecPath  Ss_podLabelsPath  Ss_replicasPath      StatefulSet
Ds_podSpecPath  Ds_podLabelsPath  (no Ds_replicasPath) DaemonSet
Cm_configPath                                          ConfigMap's embedded config
```

The same notation names the per-kind test copies: `Dp_ContainerImage`,
`Ss_ContainerImage`, `Ds_ContainerImage` - written out explicitly in
`tests.yml`, one verdict per object, selectable with ordinary `-run` patterns.
A DaemonSet has no replicas field, so there is no `Ds_replicasPath` and there
are no `Ds_` replica tests - absence is stated by not writing the test.

## Named values files and renders - no hardcoded paths

A values-file path may be written in exactly one place, `config.yml`
`valuesFiles:`, and only its NAME travels:

```yaml
valuesFiles:
  haOverlay:     chart:ci/values-ha.yaml
  regionOverlay: chart:ci/values-region.yaml

renders:
  ssPrimary:      {overrides: {workload.kind: StatefulSet}}
  metricsOn:      {overrides: {metricsService.enabled: "true"}}
  haRegionValues: {valuesFiles: [haOverlay, regionOverlay], valuesFilesOnly: true}
```

A test that the base render cannot answer names its variants:

```yaml
    render: [ssPrimary, allWorkloads]   # later entries win where they overlap
```

Tests sharing a variant share one cached `helm template` call.

## Layout

```
config.yml       configuration (see above)
tests.yml        BaseLineValues + explicit tests
standards.yaml   conventions  - every leaf checks EVERY manifest of the kind
guardrails.yaml  hard limits  - same mechanism, stricter intent
suite_test.go    the runner (go test)
engine/          the engine; own Go module, only dep gopkg.in/yaml.v3
RUN_TESTS.sh     wrapper; --help prints its header
```

Everything a run resolves is validated up front: an unknown manifest alias,
`${pathParam}`, `baseline.` key, render name, or values-file name fails the run
at load time with the declared candidates listed - never silently.

## Provenance

Ported from `../schemacheck` on 2026-08-07 and verified check-by-check: both
suites report 245 checks with identical names (modulo the `X/StatefulSet` ->
`Ss_X` renaming) and identical verdicts on the sample chart. Not ported:
mutation testing (`schemacheck/mutation_test.go`, off by default there) and the
`cmd/validate` CLI - use the schemacheck copies if needed; the data-file
validation they exercise runs at the start of every suite run here anyway.
