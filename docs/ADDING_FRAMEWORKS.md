# Adding a framework (engine)

A "framework" or "engine" is the thing that actually runs registered
tests. The terratest engine is the default; others (kuttl, chainsaw,
plain go-test, a parallel runner, …) plug in by implementing
`framework.Engine`.

## The interface

```go
type Engine interface {
    Name() string
    SupportedCategories() []Category
    Execute(ctx *Context, tests []Test) []Result
}
```

- `Name()` is what users put in `engine:` in the suite YAML.
- `SupportedCategories()` lets the runner short-circuit: a no-deploy
  engine asked to run deploy tests can simply refuse them at startup.
- `Execute()` runs the tests in the supplied order and produces one
  Result per input test. It must not panic; engines should recover
  any panics from inside `Test.Run` and convert them into a failed
  Result.

## Skeleton

```go
package mykuttl

import "github.com/k8s-testing/ktest/pkg/framework"

type Engine struct{}

func (Engine) Name() string { return "kuttl" }

func (Engine) SupportedCategories() []framework.Category {
    return []framework.Category{framework.CategoryDeploy}
}

func (Engine) Execute(ctx *framework.Context, tests []framework.Test) []framework.Result {
    out := make([]framework.Result, len(tests))
    for i, t := range tests {
        // Translate t into a kuttl Test resource, apply, watch, etc.
        // Catch panics; populate out[i].
    }
    return out
}

func init() { framework.RegisterEngine(Engine{}) }
```

Then blank-import in `cmd/ktest/main.go`:

```go
_ "github.com/k8s-testing/ktest/pkg/frameworks/mykuttl"
```

## Notes for engine authors

- Engines should treat `Test.Run` as opaque. The tests themselves call
  `ctx.Manifests()`, `ctx.Image()`, etc. Engines just provide a place
  for that work to run.
- If your engine needs extra context (a kubeconfig path, a cluster
  bootstrap function, etc.) extend `framework.Context` and document
  the new fields. The CLI builds the Context from suite YAML so adding
  fields there is the natural extension point.
- The runner runs tests sequentially today. Parallel engines are fine;
  they just need to be careful about Context state (the existing
  caches on `Context` are protected by a mutex).
