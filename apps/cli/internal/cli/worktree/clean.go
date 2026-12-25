package worktree

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
		if !dryRun && policy.MaxCount == 0 {
			if err := limits.confirm(cmd, opts.Repository, opts.JSON); err != nil {
				return err
			}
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
	yes             bool
}

func (f *LimitFlags) Bind(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.yes, "yes", false, "confirm removal of all eligible worktrees when both limits are zero")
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

// ConfirmSweep checks inherited limits before any repository or cache is changed.
func (f *LimitFlags) ConfirmSweep(cmd *cobra.Command, repo, home string, json bool) error {
	limits := f.Overrides(cmd)
	if f.yes || limits.MaxCount != nil && f.count > 0 || limits.MaxPrepared != nil && f.prepared > 0 {
		return nil
	}
	if limits.MaxCount != nil && limits.MaxPrepared != nil {
		if repo == "" {
			repo = "all registered repositories"
		}
		return f.confirm(cmd, repo, json)
	}
	if repo != "" {
		policy, err := state.LoadWorktreePolicy(cmd.Context(), repo, home)
		if err != nil {
			return cmdutil.ExecutionFailure(err)
		}
		if err := limits.Apply(&policy); err != nil {
			return err
		}
		if policy.MaxCount != 0 {
			return nil
		}
		return f.confirm(cmd, repo, json)
	}
	keys, err := limits.ZeroRetentionRepositories(home)
	if err != nil {
		return cmdutil.ExecutionFailure(err)
	}
	if len(keys) == 0 {
		return nil
	}
	return f.confirm(cmd, strings.Join(keys, ", "), json)
}

// +spec=Zero retention is interactive only for text output. Automation must acknowledge the destructive scope.
func (f *LimitFlags) confirm(cmd *cobra.Command, scope string, json bool) error {
	if f.yes {
		return nil
	}
	warning := fmt.Sprintf("Both limits are zero for %s. Remove all eligible linked worktrees, including uncommitted, untracked and ignored files? Branches remain.", scope)
	if json {
		return errors.New(warning + " Use --dry-run to preview or --yes to confirm.")
	}
	fmt.Fprint(cmd.ErrOrStderr(), warning+" [y/N] ")
	scanner := bufio.NewScanner(cmd.InOrStdin())
	if scanner.Scan() {
		switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
		case "y", "yes":
			return nil
		}
	}
	return errors.New("cleanup cancelled; use --dry-run to preview or --yes to confirm")
}
