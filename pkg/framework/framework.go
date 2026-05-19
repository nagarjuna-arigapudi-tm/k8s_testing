package framework

// Engine is the pluggable execution backend. The default engine is the
// terratest adapter in pkg/frameworks/terratest, but anything satisfying
// this interface — kuttl, chainsaw, plain go-test — can be registered.
//
// An Engine is given a fully-resolved plan and a Context; it is
// responsible for actually invoking each test's Run func and producing
// a Result per test.
type Engine interface {
	// Name identifies the engine in logs and config.
	Name() string

	// SupportedCategories returns the categories this engine knows how
	// to execute. The runner uses this to short-circuit when a config
	// asks for a category the chosen engine can't run.
	SupportedCategories() []Category

	// Execute runs the given tests in the given order, calling each
	// Test.Run with the supplied Context. It must produce one Result
	// per input test, in the same order.
	Execute(ctx *Context, tests []Test) []Result
}
