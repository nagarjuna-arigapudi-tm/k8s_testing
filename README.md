# ktest — Kubernetes Helm-chart testing framework

`ktest` runs structural and contract tests against Helm charts. Tests are
written in Go, registered into a central catalog, and selected per-suite
through YAML configuration. The execution backend is pluggable;
[terratest](https://terratest.gruntwork.io/) is the default and the
only one implemented today.

The current scope focuses on **no-deploy** tests — checks that operate
on the rendered chart and on OCI image metadata without ever needing a
cluster. A `deploy` category exists in the framework but its engine
support is intentionally stubbed for the initial phase.

## Repository layout

```
.
├── cmd/ktest               # CLI entry point
├── pkg/
│   ├── config              # YAML schema + loader
│   ├── framework           # Test/Engine interfaces, registry, context
│   ├── frameworks/
│   │   └── terratest       # Default execution engine
│   ├── helm                # `helm template` wrapper + chart resolution
│   ├── image               # crane-based OCI image inspector
│   ├── dependency          # Topological sort over implicit/explicit deps
│   └── tests/
│       ├── common/nodeploy # App-agnostic no-deploy tests
│       └── apps/
│           └── otelcollector/nodeploy
└── configs/examples        # Sample suite YAMLs
```

## Quick start

Prereqs: Go 1.21+, `helm` on `$PATH`, and network access to whichever
registries and helm repositories your suite references.

```bash
# Build
make build

# List every registered test
./bin/ktest -list-tests

# Show the plan for a suite without running it
./bin/ktest -config configs/examples/otel-collector.yaml -list

# Run the suite
./bin/ktest -config configs/examples/otel-collector.yaml
```

Exit codes: `0` all pass, `1` one or more tests failed, `2` config or
dependency validation failed.

## Configuration

A suite is a single YAML file. Minimal:

```yaml
suite_name: "my-app"
app: "my-app"
environment: "kubernetes"   # or "openshift"; default: kubernetes
engine: "terratest"

helm:
  chart_path: "./charts/my-app"
  release_name: "my-app"
  namespace: "default"

tests:
  no_deploy:
    - id: exposed_ports_vs_container_ports
    - id: oci_image_digest_pinning
```

### Environment

`environment:` switches which tests are eligible. Generic and
app-specific tests run in every environment. Tests that declare an
`Environments` list (in code) only run when the suite environment is
one of them — that's how OpenShift-only tests like `route_*` and
`scc_*` are gated.

| `environment:` | Tests scheduled |
|----------------|-----------------|
| `kubernetes` (default) | generic + app-specific |
| `openshift`            | generic + app-specific + openshift-scoped (Routes, SCC) |

Full schema is in [`pkg/config/config.go`](pkg/config/config.go);
[`configs/examples/otel-collector.yaml`](configs/examples/otel-collector.yaml)
exercises every section.

### Chart source

Either a local path or an upstream repo:

```yaml
helm:
  chart_path: "./charts/my-app"   # local
  # OR
  chart_repo:
    url: "https://open-telemetry.github.io/opentelemetry-helm-charts"
    name: "open-telemetry"
    chart: "opentelemetry-collector"
    version: "0.92.0"
```

Charts pulled from a repo are cached under `$TMPDIR/ktest-charts`.

### Test selection

Each entry can be disabled in place, which is preferable to deleting it
since it preserves intent:

```yaml
tests:
  no_deploy:
    - id: ingress_backend_port_consistency
      enabled: false
```

### App-specific parameters

Tests read parameters from `app_params.<app>.<test_id>`. The runner
flattens this so test code just looks at `ctx.AppParams[testID]`:

```yaml
app_params:
  otel-collector:
    image_registry_policy:
      allowed_registries:
        - "docker.io/otel"
        - "ghcr.io/open-telemetry"
    otel_required_receivers_present:
      required_receivers: ["otlp"]
```

### Dependencies

Tests can declare implicit dependencies in code via the `DependsOn`
field on `framework.Test`. Config files can add explicit ones:

```yaml
explicit_dependencies:
  - test: otel_pipelines_well_formed
    requires:
      - artifact_manifest_consistency
```

The runner topologically sorts both kinds of edges. Cycles surface
as an error before any test runs.

## Adding a new test

1. Pick the right package:
   - `pkg/tests/common/nodeploy` for generic checks
   - `pkg/tests/common/deploy` for cluster-requiring checks (coming)
   - `pkg/tests/apps/<app>/<category>` for app-specific checks

2. Register from `init()`:

   ```go
   func init() {
       framework.Register(framework.Test{
           ID:          "my_new_test",
           Name:        "Human-friendly name",
           Description: "What this asserts in one sentence.",
           Category:    framework.CategoryNoDeploy,
           App:         framework.AppGeneric, // or "my-app"
           DependsOn:   []string{"some_prereq"},
           Run:         myNewTest,
       })
   }

   func myNewTest(ctx *framework.Context) error {
       pods, err := ctx.PodSpecs()
       if err != nil { return err }
       // ...assertions, returning an error to fail.
       return nil
   }
   ```

3. If the CLI needs to know about it, add a blank import to
   `cmd/ktest/main.go`:

   ```go
   _ "github.com/k8s-testing/ktest/pkg/tests/myapp/nodeploy"
   ```

## Adding a new app

App-specific tests live under `pkg/tests/apps/<app>/{nodeploy,deploy}`.
Set `Test.App` to the app's name; the runner will only schedule those
tests when the suite's `app:` matches. Generic tests still run for that
app automatically.

A common pattern: extract a helper for reading the app's config out of
its ConfigMap (see `loadCollectorConfig` in
`pkg/tests/apps/otelcollector/nodeploy/otel_specific.go`).

## Adding a new framework

Implement `framework.Engine` and register in `init()`. The runner picks
engines by name from `engine:` in the suite config.

```go
package mykuttl

import "github.com/k8s-testing/ktest/pkg/framework"

type Engine struct{}

func (Engine) Name() string { return "kuttl" }
func (Engine) SupportedCategories() []framework.Category { /* ... */ }
func (Engine) Execute(ctx *framework.Context, tests []framework.Test) []framework.Result { /* ... */ }

func init() { framework.RegisterEngine(Engine{}) }
```

Then blank-import the package from `cmd/ktest/main.go`.

## Test catalog

| ID                                          | Category    | Scope     |
|---------------------------------------------|-------------|-----------|
| `artifact_manifest_consistency`             | no_deploy   | generic   |
| `exposed_ports_vs_container_ports`          | no_deploy   | generic   |
| `service_target_vs_container_ports`         | no_deploy   | generic   |
| `ingress_backend_port_consistency`          | no_deploy   | generic   |
| `sidecar_port_collision`                    | no_deploy   | generic   |
| `probe_port_vs_listening_port`              | no_deploy   | generic   |
| `image_user_vs_security_context`            | no_deploy   | generic   |
| `non_root_image_vs_psa`                     | no_deploy   | generic   |
| `readonly_root_filesystem_compatibility`    | no_deploy   | generic   |
| `capability_app_requirement`                | no_deploy   | generic   |
| `declared_volumes_vs_mounted_volumes`       | no_deploy   | generic   |
| `tls_cert_paths_match_mounts`               | no_deploy   | generic   |
| `mounted_secret_file_paths_exist`           | no_deploy   | generic   |
| `volume_permissions_vs_security_context`    | no_deploy   | generic   |
| `required_env_vars`                         | no_deploy   | generic   |
| `configmap_secret_refs_exist`               | no_deploy   | generic   |
| `oci_image_digest_pinning`                  | no_deploy   | generic   |
| `image_registry_policy`                     | no_deploy   | generic   |
| `image_labels_present`                      | no_deploy   | generic   |
| `image_pull_secret_declared`                | no_deploy   | generic   |
| `resource_requests_vs_limits`               | no_deploy   | generic   |
| `resource_limits_set`                       | no_deploy   | generic   |
| `jvm_heap_vs_memory_limit`                  | no_deploy   | generic   |
| `serviceaccount_rbac_consistency`           | no_deploy   | generic   |
| `rolebindings_reference_known_subjects`     | no_deploy   | generic   |
| `otel_otlp_ports_present`                   | no_deploy   | otel-collector |
| `otel_pipelines_well_formed`                | no_deploy   | otel-collector |
| `otel_required_receivers_present`           | no_deploy   | otel-collector |
| `otel_required_exporters_present`           | no_deploy   | otel-collector |

### OpenShift-only (env: `openshift`)

| ID                                          | Category    | Notes |
|---------------------------------------------|-------------|-------|
| `route_backend_service_exists`              | no_deploy   | Route.spec.to.name and alternateBackends must reference Services in the chart. |
| `route_backend_port_consistency`            | no_deploy   | Route.spec.port.targetPort must exist on the referenced Service. |
| `route_tls_termination_valid`               | no_deploy   | `termination` ∈ edge/passthrough/reencrypt; passthrough with inline certs is flagged; reencrypt without destinationCACertificate is flagged. |
| `route_host_uniqueness`                     | no_deploy   | No two Routes may share (host, path). |
| `route_https_enforcement`                   | no_deploy   | Opt-in via `require_https`. Forbids TLS-less routes and `edge` + `insecureEdgeTerminationPolicy=Allow`. |
| `route_wildcard_policy_allowed`             | no_deploy   | `wildcardPolicy` must be on the configured allow-list (default: None). |
| `scc_restricted_v2_compatibility`           | no_deploy   | Opt-in via `enforce: true`. Flags privileged execution, capability adds, host namespaces, disallowed volume kinds, runAsUser=0. |
| `scc_no_host_namespace_use`                 | no_deploy   | Always-on lightweight check for hostNetwork/hostPID/hostIPC. |

Run `./bin/ktest -list-tests` for descriptions.

## Mapping to the original test table

The framework covers the table you supplied; some entries from the
table were split into multiple tests where it made sense, and a few
sanity tests were added on top:

| Original entry                                         | Test ID                                  |
|--------------------------------------------------------|------------------------------------------|
| Artifact-to-Manifest Consistency                       | `artifact_manifest_consistency`          |
| Exposed Image Ports vs Deployment containerPorts       | `exposed_ports_vs_container_ports`       |
| Health Endpoint vs Probes (static portion)             | `probe_port_vs_listening_port`           |
| Image USER vs securityContext                          | `image_user_vs_security_context`         |
| Declared Volumes vs Mounted Volumes                    | `declared_volumes_vs_mounted_volumes`    |
| Required Env Vars vs ConfigMaps/Secrets                | `required_env_vars` + `configmap_secret_refs_exist` |
| TLS Cert Paths vs Mounted Secrets                      | `tls_cert_paths_match_mounts`            |
| Non-Root Image vs Pod Security Policy                  | `non_root_image_vs_psa`                  |
| Image Labels/SBOM Presence                             | `image_labels_present`                   |
| Service targetPort vs containerPort                    | `service_target_vs_container_ports`      |
| Ingress Backend Port Consistency                       | `ingress_backend_port_consistency`       |
| ServiceAccount vs RBAC                                 | `serviceaccount_rbac_consistency` + `rolebindings_reference_known_subjects` |
| Volume Permissions vs securityContext                  | `volume_permissions_vs_security_context` |
| JVM Heap Settings vs Resource Limits                   | `jvm_heap_vs_memory_limit`               |
| Image Pull Secret Validation                           | `image_pull_secret_declared`             |
| Sidecar Port Collision                                 | `sidecar_port_collision`                 |
| Mounted Secret/File Path Validation                    | `mounted_secret_file_paths_exist`        |
| OCI Image Digest Pinning                               | `oci_image_digest_pinning`               |
| Image Registry Policy                                  | `image_registry_policy`                  |
| Container Capability vs App Requirement                | `capability_app_requirement`             |
| ReadOnlyRootFilesystem Compatibility                   | `readonly_root_filesystem_compatibility` |

Added (not in the original table) because they're cheap and catch real
production issues:

- `resource_requests_vs_limits` — `requests > limits` is rejected by
  the API server but easy to slip past with templated values.
- `resource_limits_set` — flags containers that have no memory limit,
  i.e. they can consume node memory unbounded.

Deferred to the deploy category (need a running pod to evaluate):

- Image Architecture vs Node Architecture
- Entrypoint/CMD vs Startup Probes (runtime timing)
- Init Container Dependency Validation (post-init artifact checks)
- Distroless Image Compatibility (runtime tooling discovery)

## Design notes

- **Pluggable engines.** Engines satisfy `framework.Engine`. Tests
  don't know which engine runs them; switching from terratest to e.g.
  chainsaw is purely additive.
- **Single binary.** `cmd/ktest` blank-imports every test package so
  all registrations happen at startup. There is no plugin/dynamic
  loading.
- **Deterministic plans.** Test order is stable across runs (tie-break
  on test ID), so failures reproduce.
- **Single Helm render.** `Context.Manifests()` caches the result, so
  the chart is rendered once even when many tests consume it.
- **Single image fetch.** `Context.Image()` caches by reference;
  registry calls happen at most once per image per suite.

## Limitations / next steps

- Deploy-category tests need a cluster harness (kind/minikube/existing).
  The engine and category are scaffolded; tests aren't.
- Selector matching in `service_target_vs_container_ports` is currently
  conservative (treats all pods as candidates). Tight matching needs
  label propagation through the manifest decoder.
- Image-architecture validation needs node info, hence deploy-category.
- The image inspector uses crane's anonymous keychain. For private
  registries, wire up `crane.WithAuthFromKeychain(authn.DefaultKeychain)`
  on `image.CraneInspector.Options`.
