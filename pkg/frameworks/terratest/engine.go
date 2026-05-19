// Package terratest provides the default execution engine. It wraps
// each framework.Test as something runnable through terratest's
// idioms (panicking on assertion failure, captured by recover() here).
//
// We import gruntwork-io/terratest packages only where they add real
// value — most no-deploy tests just need our framework.Context and a
// few k8s YAML helpers. The terratest helpers shine once tests start
// hitting a live cluster, which is the deploy-category work.
package terratest

import (
	"fmt"

	"github.com/k8s-testing/ktest/pkg/framework"
)

// Engine is the default execution backend.
type Engine struct {
	Logger framework.Logger
}

var _ framework.Engine = (*Engine)(nil)

func (e *Engine) Name() string { return "terratest" }

func (e *Engine) SupportedCategories() []framework.Category {
	// We currently implement no-deploy fully and stub deploy. Once a
	// real cluster harness is wired in, return both.
	return []framework.Category{framework.CategoryNoDeploy}
}

// Execute runs each test sequentially. Failures in one test do not stop
// the suite — every test gets a chance to report its own outcome.
// Panics inside a Test.Run (which terratest assertions trigger) are
// caught and converted into a failed Result so other tests proceed.
func (e *Engine) Execute(ctx *framework.Context, tests []framework.Test) []framework.Result {
	results := make([]framework.Result, len(tests))
	for i, t := range tests {
		results[i] = e.runOne(ctx, t)
	}
	return results
}

func (e *Engine) runOne(ctx *framework.Context, t framework.Test) (res framework.Result) {
	res.TestID = t.ID
	defer func() {
		if r := recover(); r != nil {
			res.Passed = false
			res.Reason = fmt.Sprintf("panic: %v", r)
		}
	}()
	if ctx.Logger != nil {
		ctx.Logger.Logf("→ %s (%s)", t.ID, t.Name)
	}
	if err := t.Run(ctx); err != nil {
		res.Passed = false
		res.Reason = err.Error()
		return
	}
	res.Passed = true
	return
}

// init registers the engine into the framework's engine registry so it
// can be selected by name from config files.
func init() {
	framework.RegisterEngine(&Engine{})
}
