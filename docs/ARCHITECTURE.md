# Architecture

```
                            ┌─────────────────────┐
                            │  cmd/ktest (CLI)    │
                            └──────────┬──────────┘
                                       │
                ┌──────────────────────┼──────────────────────┐
                │                      │                      │
       ┌────────▼────────┐    ┌────────▼────────┐    ┌────────▼────────┐
       │ pkg/config      │    │ pkg/framework   │    │ pkg/dependency  │
       │  Suite + Loader │    │  Test, Engine,  │    │  Topo-sort      │
       │                 │    │  Registry, Ctx  │    │                 │
       └─────────────────┘    └────────┬────────┘    └─────────────────┘
                                       │
                ┌──────────────────────┼──────────────────────┐
                │                      │                      │
       ┌────────▼────────┐    ┌────────▼────────┐    ┌────────▼────────┐
       │ pkg/helm        │    │ pkg/image       │    │ pkg/frameworks/ │
       │  helm template  │    │  crane inspect  │    │  terratest      │
       │                 │    │                 │    │                 │
       └─────────────────┘    └─────────────────┘    └─────────────────┘
                                       │
                            ┌──────────▼──────────┐
                            │  pkg/tests/...      │
                            │  registered via     │
                            │  init() side-effect │
                            └─────────────────────┘
```

## Lifecycle of one suite run

1. **CLI parses flags** and reads the suite YAML (`pkg/config`).
2. **Chart is resolved.** Local path → absolute path. Remote repo →
   `helm pull` into a temp cache.
3. **Tests are selected.** Each `tests.no_deploy[]` / `tests.deploy[]`
   entry is looked up in the global registry. Mismatched apps are
   filtered out with a log line.
4. **Dependencies are validated.** Explicit edges from the config and
   implicit edges from `Test.DependsOn` are checked for missing
   prerequisites.
5. **Dependencies are resolved.** Kahn's algorithm produces a linear
   plan with deterministic tie-breaking (smallest ID first).
6. **Context is built** with the configured renderer and image
   inspector. `AppParams` is flattened so test code can index by ID.
7. **Engine executes the plan.** Terratest engine runs each test
   sequentially, recovering panics, and emitting one `Result` per test.
8. **Results are printed and exit code set.** Any failure → exit 1.

## Why a custom Engine interface?

Terratest is great as a *library* but not as a test orchestrator: tests
in terratest are plain `func TestX(*testing.T)` invoked by `go test`.
That's fine for a single repo but doesn't fit a model where you want
config-driven selection across many apps and projects.

The `framework.Engine` interface decouples test definitions (which know
what to assert) from execution (which knows how to invoke and report).
Today the engine is terratest-flavored — panics treated as failures,
log lines prefixed — but tomorrow it could be a wrapper that translates
tests into chainsaw `Test` resources or kuttl YAML.

## Why side-effect imports for test registration?

`init()` functions register tests into a global map. The alternative is
explicit registration from `main()`, which scales badly: every new test
package needs a code change in main.

The trade-off is that adding a test package without a blank import in
`cmd/ktest/main.go` means the test is invisible to the CLI. This is
documented in [README → Adding a new test](../README.md#adding-a-new-test).

## Why `helm template` shell-out vs Helm Go API?

The Helm Go API works, but:

- It drags in ~250 packages of transitive deps (chartmuseum, etc.).
- Its behavior occasionally diverges from the CLI in edge cases
  (post-renderers, lookup function disabling), and the CLI is what
  users run in their pipelines. Matching the CLI is what we want.
- Shelling out makes the implementation roughly thirty lines.

We pay the cost of a process spawn per render. The `Context.Manifests`
cache means that's once per suite.

## Why crane for image inspection?

Crane (google/go-containerregistry) does what we need without a Docker
daemon: pull a manifest, parse the config blob. That makes the tests
runnable in CI containers and on developer laptops without any extra
setup. We never need to *run* the image, just inspect it.

For private registries the crane keychain options can be plumbed
through `image.CraneInspector.Options`.
