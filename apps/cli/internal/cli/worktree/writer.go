package worktree

import (
	"context"
	"fmt"
	"time"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go/state"
	"github.com/spf13/cobra"
)

func newWriterCommand(opts *cmdutil.Options) *cobra.Command {
	root := &cobra.Command{Use: "writer", Short: "Inspect and coordinate a checkout writer"}
	for _, action := range []string{"status", "claim", "release"} {
		var owner string
		var pid int
		var ttl time.Duration
		cmd := &cobra.Command{Use: action, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), opts.Timeout)
			defer cancel()
			result, err := state.CheckoutWriterState(ctx, opts.Repository, action, owner, pid, ttl)
			if err != nil {
				return cmdutil.ExecutionFailure(err)
			}
			if opts.JSON {
				return cmdutil.JSON(cmd.OutOrStdout(), result)
			}
			cmdutil.Record(cmd.OutOrStdout(), result)
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s", result.Action, result.Checkout)
			if result.Writer != nil {
				fmt.Fprintf(cmd.OutOrStdout(), " owner=%s", result.Writer.Owner)
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return nil
		}}
		if action != "status" {
			cmd.Flags().StringVar(&owner, "owner", "", "opaque writer identity")
			_ = cmd.MarkFlagRequired("owner")
		}
		if action == "claim" {
			cmd.Flags().IntVar(&pid, "pid", 0, "long-lived owner process, if known")
			cmd.Flags().DurationVar(&ttl, "ttl", 30*time.Minute, "retain the claim for this long after refresh even if the process exits")
		}
		root.AddCommand(cmd)
	}
	return root
}
