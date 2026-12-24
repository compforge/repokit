package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go/worktree"
	"github.com/spf13/cobra"
)

func newOverlapCommand(opts *cmdutil.Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "overlap [left right]",
		Short: "Compare file, hunk, symbol and dependency overlap between worktrees",
		Long:  "Compare two worktrees by directory name (primary for the main checkout), or omit both to compare all registered pairs. Includes committed changes since each pair's merge base and current working files. Findings are advisory.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 0 && (len(args) != 2 || args[0] == args[1]) {
				return errors.New("provide two distinct worktree names or omit both")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Timeout <= 0 {
				return errors.New("--timeout must be positive")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), opts.Timeout)
			defer cancel()
			r, err := worktree.Overlap(ctx, opts.Repository, args...)
			if err != nil {
				return cmdutil.ExecutionFailure(err)
			}
			out := cmd.OutOrStdout()
			if opts.JSON {
				return cmdutil.JSON(out, r)
			}
			cmdutil.Record(out, r)
			fmt.Fprintf(out, "%d worktrees, %d pairs, complete=%t\n", len(r.Worktrees), len(r.Pairs), r.Complete)
			for _, pair := range r.Pairs {
				fmt.Fprintf(out, "%s / %s  base=%s  complete=%t\n", pair.Left, pair.Right, pair.Base, pair.Complete)
				if len(pair.Files)+len(pair.Dependencies) == 0 && pair.Complete {
					fmt.Fprintln(out, "  no overlap detected")
				}
				for _, f := range pair.Files {
					fmt.Fprintf(out, "  file %q\n", f.Path)
					for _, h := range f.Hunks {
						if h.Count == 0 {
							fmt.Fprintf(out, "    shared insertion at %d\n", h.Start)
						} else {
							fmt.Fprintf(out, "    shared base lines %d-%d\n", h.Start, h.Start+h.Count-1)
						}
					}
					if len(f.Symbols) > 0 {
						fmt.Fprintf(out, "    symbols %s\n", strings.Join(f.Symbols, ", "))
					}
				}
				for _, dep := range pair.Dependencies {
					fmt.Fprintf(out, "  dependency from %s: %q -> %q (%s, %s)\n", dep.From, dep.Source, dep.Affected, dep.Version, dep.Confidence)
				}
			}
			for _, d := range r.Diagnostics {
				fmt.Fprintf(out, "  warning [%s] %s %s %s\n", d.Worktree, d.Code, d.Path, d.Message)
			}
			return nil
		},
	}
	return cmd
}
