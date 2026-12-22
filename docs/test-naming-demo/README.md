# test-naming-demo

A self-contained, runnable demonstration that in this suite a **test name is data,
not a function name**. No Helm, no dependencies — just Go's `testing` package.

Full write-up: [`../../TEST_NAMING_EXPLAINED.md`](../../TEST_NAMING_EXPLAINED.md).

## Files

| File | Role |
|---|---|
| `config.go` | the table — two `Check` entries with different `Name` fields |
| `demo_test.go` | the runner — ONE function, `TestChecks`, that loops the table |
| `go.mod` | standalone module (`go 1.23`) |

## Run

```bash
go test -v ./...          # two named subtests appear under one function
go test -list '.*' ./...  # only ONE function is listed
go test -run 'TestChecks/RoleBindingReferencesRenderedRole' -v ./...   # target one by name
```

The gap between the first command (two tests) and the second (one function) is
the whole point: the names come from the `Name` fields in `config.go`, carried
into `t.Run(check.Name, ...)`.

Add a third entry to `Checks` in `config.go`, re-run `go test -v`, and a third
named test appears — with no new function written.
