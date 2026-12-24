package worktree

import (
	"context"
	"errors"
	"fmt"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go/worktree"
	"github.com/spf13/cobra"
)

func newMergeCommand(opts *cmdutil.Options) *cobra.Command {
	var options worktree.MergeOptions
	selection := &options.Selection
	cmd := &cobra.Command{
		Use:   "merge <name>",
		Short: "Merge uncommitted changes from a named worktree into the target checkout",
		Long:  "Merge selected changes from <primary>/.worktrees/<name> into the working files of --repo. Both checkouts must have the same HEAD. Both indexes and the source files stay unchanged. Use --dry-run to preview the merge.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flag("repo").Changed || opts.Repository == "" || opts.Timeout <= 0 {
				return errors.New("an explicit target --repo and a positive --timeout are required")
			}
			if cmd.Flags().Changed("tree") && options.ExpectedSourceTree == "" {
				return errors.New("--tree requires the source tree ID")
			}
			if selection.Mode != "tracked" && selection.Mode != "staged" && selection.Mode != "files" || (selection.Mode == "files") != (len(selection.Paths) > 0) {
				return errors.New("choose tracked, staged or files (only files requires one or more --file arguments)")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), opts.Timeout)
			defer cancel()
			r, err := worktree.Merge(ctx, opts.Repository, args[0], options)
			out := cmd.OutOrStdout()
			if opts.JSON {
				if e := cmdutil.JSON(out, r); e != nil {
					return e
				}
			} else {
				cmdutil.Record(out, r)
				fmt.Fprintf(out, "%s %s -> %s (mode=%s, dry-run=%t, attempted=%t, applied=%t)\n", r.Status, args[0], opts.Repository, selection.Mode, options.DryRun, r.WriteAttempted, r.Applied)
				if r.Source.Head != "" {
					fmt.Fprintf(out, "Source %s HEAD=%s tree=%s\n", r.Source.Branch, r.Source.Head, r.Source.Tree)
				}
				if r.Target.Head != "" {
					fmt.Fprintf(out, "Target %s HEAD=%s tree=%s\n", r.Target.Branch, r.Target.Head, r.Target.Tree)
				}
				for _, path := range r.Conflicts {
					fmt.Fprintf(out, "conflict %q\n", path)
				}
				for _, path := range r.Paths {
					fmt.Fprintf(out, "change %q\n", path)
				}
				if r.Tree != "" {
					fmt.Fprintf(out, "Merged tree=%s\n", r.Tree)
				}
			}
			return cmdutil.ExecutionFailure(err)
		},
	}
	cmd.Flags().StringVar(&selection.Mode, "mode", "tracked", "source selection: tracked, staged or files")
	cmd.Flags().StringArrayVar(&selection.Paths, "file", nil, "literal source path relative to its root (repeat for files mode)")
	cmd.Flags().BoolVar(&options.DryRun, "dry-run", false, "preview changes and conflicts without updating working files")
	cmd.Flags().StringVar(&options.ExpectedSourceTree, "tree", "", "require the selected source content to match this full Git tree ID")
	cmd.Flags().StringVar(&options.Owner, "owner", "", "target writer identity, required to update a claimed checkout")
	return cmd
}
