# RepoKit for Go

Import `github.com/compforge/repokit/toolkit/go` (package `repokit`) to inspect organization,
capture content identity, analyze changes and build code graphs in your process.

```go
import "github.com/compforge/repokit/toolkit/go"

report, err := repokit.Inspect(ctx, repokit.InputRequest{Repository: repoPath})
```

Check the error, then `report.Complete` and `report.Diagnostics`. `report.Owner(path)` returns
the deepest owning component for a repository-relative path, including a deleted file.
Repository, Component and Product identities come from quality-harness common.

Calls may invoke Git. They do not launch the CLI, execute project commands or persist CLI history.
Callers own context deadlines, output and policy. See [repository inspection](../../docs/repository.md)
and the [project overview](../../README.md) for the other APIs and their limits.

Within this repository, `go.work` selects the local toolkit and CLI modules. Run `make lint`,
`make test` and `make build` here for this component. Contract tests use the shared repository
fixtures; the library itself can be built independently with `GOWORK=off go build ./...`.

## Diff and fragment extraction

```go
diff, err := repokit.Diff(ctx, repokit.DiffRequest{Repository: repoPath, Base: "main"})
if err != nil { return err }
// Inspect diff.Changes directly, or select paths before splitting edits.
selected := diff.Select("src/main.go")
report, err := repokit.SplitDiff(ctx, selected)
```

`Diff` captures patches and before/after source without parsing code or component configuration.
`SplitDiff` uses the retained source and returns fragments, changes and diagnostics.
`ReadSource` and `SourceFiles` expose the same captured source to other consumers. Keep this result
in memory: its JSON is a display report and does not serialize the retained repository snapshots.
For static impact and test candidates, call `AnalyzeImpact` explicitly. Review state, test execution
and acceptance policy belong to callers.
