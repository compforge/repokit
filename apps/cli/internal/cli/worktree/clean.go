package worktree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go/state"
	"github.com/spf13/cobra"
)

func newCleanCommand(opts *cmdutil.Options) *cobra.Command {
	var dryRun bool
	var limits LimitFlags
	cmd := &cobra.Command{Use: "clean", Short: "Remove old worktrees and release old dependency environments", Long: "Rank linked worktrees by creation time. Keep the newest max_prepared intact, release owned Depot dependencies through max_count, and remove older worktrees with all local contents. Branch refs remain. Current checkouts and Git locks are protected.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if opts.Timeout <= 0 {
			return errors.New("--timeout must be positive")
		}
		ctx := cmd.Context()
		policy, err := state.LoadWorktreePolicy(ctx, opts.Repository, opts.Home)
		if err != nil {
			return cmdutil.ExecutionFailure(err)
		}
		if err = limits.Overrides(cmd).Apply(&policy); err != nil {
			return err
		}
		home, err := state.ResolveHome(opts.Home)
		if err != nil {
			return cmdutil.ExecutionFailure(err)
		}
		cwd, err := os.Getwd()
		if err == nil {
			cwd, err = filepath.EvalSymlinks(cwd)
		}
		if err != nil {
			return cmdutil.ExecutionFailure(err)
		}
		request := state.WorktreeCleanOptions{ProtectedPaths: []string{cwd}, Timeout: opts.Timeout, Policy: &policy, DryRun: dryRun, Home: home}
		report, err := state.CleanWorktrees(ctx, opts.Repository, request)
		if !opts.JSON {
			cmdutil.Record(cmd.OutOrStdout(), report)
		}
		if opts.JSON {
			if outputErr := cmdutil.JSON(cmd.OutOrStdout(), report); outputErr != nil {
				return cmdutil.ExecutionFailure(outputErr)
			}
		} else {
			for _, action := range report.Actions {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %s %s (%s)\n", action.Status, action.Action, action.Path, action.Reason)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Remaining: %d worktrees\n", report.RemainingCount)
			for _, issue := range report.Errors {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", issue)
			}
		}
		if err != nil {
			return cmdutil.ExecutionFailure(err)
		}
		if len(report.Errors) > 0 {
			return cmdutil.ExecutionFailure(&cmdutil.ResultFailure{Message: "worktree maintenance incomplete"})
		}
		return nil
	}}
	cmd.Flags().DurationVar(&opts.Timeout, "timeout", opts.Timeout, "cumulative cleanup time budget per worktree")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show decisions without deleting resources")
	limits.Bind(cmd)
	return cmd
}

// LimitFlags provides the worktree retention flags shared by the cleanup commands.
type LimitFlags struct {
	count, prepared int
}

func (f *LimitFlags) Bind(cmd *cobra.Command) {
	defaults := state.DefaultWorktreePolicy()
	cmd.Flags().IntVar(&f.count, "max-count", defaults.MaxCount, "maximum linked worktrees per clone (repository config by default)")
	cmd.Flags().IntVar(&f.prepared, "max-prepared", defaults.MaxPrepared, "number of newest linked worktrees per clone to retain intact (repository config by default)")
}

func (f *LimitFlags) Overrides(cmd *cobra.Command) state.WorktreeLimits {
	var limits state.WorktreeLimits
	if cmd.Flags().Changed("max-count") {
		limits.MaxCount = &f.count
	}
	if cmd.Flags().Changed("max-prepared") {
		limits.MaxPrepared = &f.prepared
	}
	return limits
}
