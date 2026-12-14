package cli

import (
	"context"
	"fmt"

	"github.com/compforge/go-stdx/timeline"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/spf13/cobra"
)

func newDiffCommand(opts *cmdutil.Options) *cobra.Command   { return newComparisonCommand(opts, false) }
func newImpactCommand(opts *cmdutil.Options) *cobra.Command { return newComparisonCommand(opts, true) }

func newComparisonCommand(opts *cmdutil.Options, impact bool) *cobra.Command {
	var base, head, patchFile string
	var staged, showFragments bool
	var maxFiles, maxNodes, maxRelations int
	var maxSnapshotBytes int64
	var testDirs, changedFiles []string
	command := &cobra.Command{
		Use:   "diff",
		Short: "Show captured changes, optionally splitting edits into fragments",
		Long: `Capture an exact Git comparison without graph or impact analysis.
The target is the working tree (including untracked files), index, commit, or an
in-memory patch postimage. Add --fragments to extract source fragments from the captured diff.`,
		Example: `  repocli diff --repo /path/to/repo --base main --json
  repocli diff --base main --fragments`,
		Args: cobra.NoArgs,
		PreRunE: func(_ *cobra.Command, _ []string) error {
			if opts.Timeout <= 0 {
				return fmt.Errorf("--timeout must be positive")
			}
			return (repokit.DiffRequest{TestDirs: testDirs, MaxFiles: maxFiles, MaxNodes: maxNodes, MaxRelations: maxRelations, MaxSnapshotBytes: maxSnapshotBytes}).Validate()
		},
		RunE: func(command *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(command.Context(), opts.Timeout)
			defer cancel()
			id := startDiffTimeline(ctx, command.Name())
			ctx = timeline.NewStageContext(ctx, timeline.StageRef{TimelineID: id})
			request := repokit.DiffRequest{
				Repository: opts.Repository, Base: base, PatchFile: patchFile,
				TestDirs: testDirs, Stdin: command.InOrStdin(),
				Head: head, Staged: staged, ChangedFiles: changedFiles,
				MaxFiles: maxFiles, MaxNodes: maxNodes, MaxRelations: maxRelations, MaxSnapshotBytes: maxSnapshotBytes,
			}
			var record diffRecord
			var analysisErr error
			var output func() error
			if impact {
				result, err := repokit.AnalyzeImpact(ctx, request)
				analysisErr = err
				record = diffRecord{Checkout: result.Checkout, From: result.Base, To: result.Head, Input: result.Input, Snapshot: result.Snapshot}
				output = func() error { return writeReport(command.OutOrStdout(), result, opts.JSON) }
			} else {
				captured, err := repokit.Diff(ctx, request)
				analysisErr = err
				record = diffRecord{Checkout: captured.Checkout, From: captured.Base, To: captured.Head, Input: captured.Input, Snapshot: captured.AfterSnapshot}
				if err == nil && showFragments {
					fragments, err := repokit.SplitDiff(ctx, captured)
					analysisErr = err
					output = func() error { return writeFragments(command.OutOrStdout(), fragments, opts.JSON) }
				} else {
					output = func() error { return writeRawDiff(command.OutOrStdout(), captured, opts.JSON) }
				}
			}
			// Every analysis path closes its operation before output. A stdout
			// failure cannot rewrite the already completed analysis outcome.
			snapshot := finishDiffTimeline(ctx, id, analysisErr)
			recordDiff(ctx, request, record, opts.Timeout, snapshot, analysisErr)
			if analysisErr != nil {
				return executionFailure(analysisErr)
			}
			if err := output(); err != nil {
				return executionFailure(err)
			}
			return nil
		},
	}
	if impact {
		command.Use = "impact"
		command.Short = "Analyze affected files and recommend tests"
		command.Long = "Analyze a Git comparison using bounded code graphs. Results are static estimates, not test verdicts."
		command.Example = "repocli impact --base main --test-dir tests --json"
	}
	flags := command.Flags()
	if !impact {
		flags.BoolVar(&showFragments, "fragments", false, "split captured changes into source fragments")
	}
	flags.StringVar(&base, "base", "HEAD", "exact base commit/ref")
	flags.StringVar(&head, "head", "", "compare against this commit/ref instead of the working tree")
	flags.BoolVar(&staged, "staged", false, "compare against the index")
	flags.StringArrayVar(&changedFiles, "changed-file", nil, "select changed paths, retaining captured dependency sources (repeatable)")
	flags.StringVar(&patchFile, "file", "", "Git patch file, or - for stdin")
	// StringArray preserves a directory containing commas as one path.
	if impact {
		flags.Int64Var(&maxSnapshotBytes, "max-snapshot-bytes", 0, "maximum captured source bytes per snapshot (0 uses 128 MiB)")
		flags.IntVar(&maxFiles, "max-files", repokit.DefaultImpactMaxFiles, "maximum captured files and parsed source files per snapshot (0 uses default)")
		flags.IntVar(&maxNodes, "max-nodes", repokit.DefaultImpactMaxNodes, "maximum source graph nodes per snapshot (0 uses default)")
		flags.IntVar(&maxRelations, "max-relations", repokit.DefaultImpactMaxRelations, "maximum source graph relations per snapshot (0 uses default)")
		flags.StringArrayVar(&testDirs, "test-dir", nil, "test candidate directory relative to repo root; overrides default discovery (repeatable)")
		_ = command.MarkFlagDirname("test-dir")
	}
	_ = command.MarkFlagFilename("file")
	command.MarkFlagsMutuallyExclusive("head", "staged", "file")
	return command
}
