# Adding a test

This is the short version of the README section, with more detail.

## Decision tree

- **Generic vs app-specific?**
  Generic tests live in `pkg/tests/common/<category>`. App-specific
  tests live in `pkg/tests/apps/<app>/<category>` and set `Test.App`
  to the app name. A test that uses one specific app's config schema
  (like the otel collector's `service.pipelines`) is app-specific.

- **Needs a deployment?**
  If the assertion can be made from rendered manifests, image
  metadata, or static config: `CategoryNoDeploy`. If it needs a live
  pod, real network, or runtime probes: `CategoryDeploy`.

- **Environment-scoped?**
  Tests that depend on CRDs or behaviors unique to a distribution
  (e.g. OpenShift Routes, SCCs) set `Environments` so they only run
  when the suite targets that distribution. Generic tests should
  leave `Environments` empty.
  Layout follows the same idea: OpenShift-only tests live in
  `pkg/tests/common/openshift/<category>` (or
  `pkg/tests/apps/<app>/openshift/<category>` for app-specific ones).

- **Needs configuration?**
  Tests parameterised by the user (allowed registries, required env
  vars, etc.) read from `ctx.AppParams[testID]`. Provide sensible
  defaults so the test does something useful even without config.

## Skeleton

```go
package nodeploy

import (
    "github.com/k8s-testing/ktest/pkg/framework"
)

func init() {
    framework.Register(framework.Test{
        ID:          "my_check",
        Name:        "Short human label",
        Description: "One sentence: what is asserted.",
        Category:    framework.CategoryNoDeploy,
        App:         framework.AppGeneric, // or "my-app"
        DependsOn:   []string{"prereq_test_id"}, // optional
        Environments: []string{framework.EnvOpenShift}, // omit for any-env
        Run:         myCheck,
    })
}

func myCheck(ctx *framework.Context) error {
    pods, err := ctx.PodSpecs()
    if err != nil {
        return err
    }
    var violations []string
    for _, p := range pods {
        // ...
    }
    return joinViolations(violations) // helper in ports.go
}
```

## What `Context` gives you

| Method                        | Returns                                      |
|-------------------------------|----------------------------------------------|
| `ctx.Manifests()`             | `[]runtime.Object` from the rendered chart. Cached. |
| `ctx.PodSpecs()`              | All workload pod specs, with their owning kind/name. |
| `ctx.Image(ref)`              | OCI image config (USER, EXPOSE, labels, …). Cached. |
| `ctx.AppParams[testID]`       | Raw `map[string]interface{}` from suite config. |

Tests are expected to call these on demand; the caching layer makes
repeat calls cheap.

## Error conventions

- Return `nil` on success.
- Return an `error` describing the failure on assertion violation. The
  framework prints it under `FAIL  <id>`.
- For internal errors (e.g. registry unreachable, malformed manifest)
  also return an `error`. The runner can't distinguish these from
  assertion failures and treats both as a fail. That's intentional —
  unreliable infrastructure is a test failure.

## Style

- Aggregate all violations and report them in one error, rather than
  returning at the first failure. Users want the full picture.
- Prefix each violation with `<Kind>/<name> container <name>: ...` so
  multi-pod / multi-container charts are easy to diagnose.
- Skip silently if the relevant app parameter is unset and the test
  doesn't have a sensible default (e.g. `tls_cert_paths_match_mounts`
  with empty `tls_paths`).

## Wiring

Add a blank import to `cmd/ktest/main.go`:

```go
_ "github.com/k8s-testing/ktest/pkg/tests/myapp/nodeploy"
```

Without this the test isn't reachable from the CLI even though it
compiles. The blank import is the single point you have to remember to
update.

## Testing the test

There's no test harness for the framework yet — the no-deploy tests are
trivially testable by writing a small `_test.go` that builds a
synthetic `*framework.Context` with stub manifests and image data,
then calls the `Run` func directly.
