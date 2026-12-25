package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/compforge/quality-harness/sdks/go/common"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/apps/cli/internal/cli/forgeaccess"
	"github.com/compforge/repokit/apps/cli/internal/cli/worktree"
	repokit "github.com/compforge/repokit/toolkit/go"
	"github.com/compforge/repokit/toolkit/go/state"
	"github.com/spf13/cobra"
)

func newCleanCommand(opts *cmdutil.Options) *cobra.Command {
	var flags worktree.LimitFlags
	var days int
	var dry bool
	var connection forgeaccess.Options
	command := &cobra.Command{Use: "clean", Short: "Apply worktree retention and reclaim inactive repository state",
		Long: "Apply worktree retention and reclaim inactive repository state. Without --repo, scan all recorded repositories in the selected home. Each clone keeps its newest max_prepared worktrees intact, releases Depot dependencies up to max_count, and removes older worktrees. Eligible worktrees are removed with all local contents, including uncommitted and ignored files; branch refs remain. Primary/current checkouts and Git locks remain protected. Missing repository access times count as oldest.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 || days > 36500 {
				return errors.New("--inactive-days must be between 1 and 36500")
			}
			limits := flags.Overrides(cmd)
			if err := limits.Validate(); err != nil {
				return err
			}
			if err := connection.Validate(opts); err != nil {
				return err
			}
			ctx := cmd.Context()
			cwd, err := os.Getwd()
			if err != nil {
				return executionFailure(err)
			}
			selected := ""
			if cmd.Flags().Changed("repo") {
				selected = opts.Repository
			}
			if !dry {
				if err := flags.ConfirmSweep(cmd, selected, opts.Home, opts.JSON); err != nil {
					return err
				}
			}
			report, err := repokit.Clean(ctx, state.CleanOptions{MergedPR: func(ctx context.Context, repository common.Repository, number int) (bool, error) {
				return connection.MergedPR(ctx, repository, number, opts.Home)
			}, WorktreeLimits: limits, Home: opts.Home, Repository: selected, InactiveDays: days, DryRun: dry, CurrentDirectory: cwd, WorktreeTimeout: opts.Timeout})
			if opts.JSON {
				_ = cmdutil.JSON(cmd.OutOrStdout(), report)
			} else {
				cmdutil.Record(cmd.OutOrStdout(), report)
				fmt.Fprintf(cmd.OutOrStdout(), "Cleanup: %d actions; %d errors; estimated reclaimable bytes: %d (dry-run=%t)\n", len(report.Actions), len(report.Errors), report.EstimatedBytes, dry)
				for _, a := range report.Actions {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: %s %s (%s; %d estimated bytes)\n", a.Status, a.Action, a.Path, a.Reason, a.EstimatedBytes)
				}
				// +spec=Partial cleanup failures must expose their causes in text as well as JSON.
				for _, issue := range report.Errors {
					fmt.Fprintln(cmd.ErrOrStderr(), "error:", issue)
				}
			}
			if err != nil {
				return executionFailure(err)
			}
			if len(report.Errors) > 0 {
				return &resultFailure{Message: "cleanup incomplete"}
			}
			return nil
		}}
	command.Flags().DurationVar(&opts.Timeout, "timeout", opts.Timeout, "cumulative cleanup time budget per worktree; repository caches have no time limit")
	command.Flags().BoolVar(&dry, "dry-run", false, "preview decisions without deleting resources")
	command.Flags().IntVar(&days, "inactive-days", state.DefaultInactiveDays, "minimum days since repository state was accessed")
	flags.Bind(command)
	connection.Flags(command)
	return command
}
