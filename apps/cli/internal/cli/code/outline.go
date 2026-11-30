package code

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/spf13/cobra"
)

func newOutlineCommand(opts *cmdutil.Options) *cobra.Command {
	var file, at string
	cmd := &cobra.Command{
		Use:     "outline",
		Short:   "Show a file or type as a tree of declarations and source ranges",
		Args:    cobra.NoArgs,
		Example: "  repocli code outline --file service.go\n  repocli code outline --at service.go:18:6",
		RunE: func(cmd *cobra.Command, _ []string) error {
			target := repokit.OutlineTarget{Path: path.Clean(file)}
			if cmd.Flags().Changed("at") {
				pos, err := symbolPosition(at)
				if err != nil {
					return err
				}
				target = repokit.OutlineTarget{Path: pos.Path, Line: pos.Line, Column: pos.Column}
			}
			if opts.Timeout <= 0 {
				return fmt.Errorf("--timeout must be positive")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), opts.Timeout)
			defer cancel()
			r, err := repokit.CodeOutline(ctx, repokit.InputRequest{Repository: opts.Repository}, target)
			return deliverLookup(cmd.OutOrStdout(), opts.JSON, r, r.Snapshot, err, writeOutline)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "repository-relative source file")
	cmd.Flags().StringVar(&at, "at", "", "type declaration name at file:line:column")
	cmd.MarkFlagsOneRequired("file", "at")
	cmd.MarkFlagsMutuallyExclusive("file", "at")
	return cmd
}

func writeOutline(w io.Writer, r repokit.OutlineReport) error {
	if _, err := fmt.Fprintln(w, r.Path); err != nil {
		return err
	}
	var write func([]*repokit.OutlineEntry, int) error
	write = func(entries []*repokit.OutlineEntry, depth int) error {
		for _, entry := range entries {
			loc := entry.Location
			span := fmt.Sprintf("L%d", loc.Line)
			if end := loc.EndLine; end > loc.Line {
				if loc.EndColumn == 1 {
					end--
				}
				if end > loc.Line {
					span += fmt.Sprintf("–%d", end)
				}
			}
			if loc.Path != r.Path {
				span = loc.Path + ":" + span
			}
			header := strings.Join(strings.Fields(entry.Signature), " ")
			if header == "" {
				header = entry.Name
			}
			if runes := []rune(header); len(runes) > 160 {
				header = string(runes[:159]) + "…"
			}
			at := ""
			if n := entry.NameLocation; n != nil {
				at = fmt.Sprintf("  @%d:%d", n.Line, n.Column)
			}
			if _, err := fmt.Fprintf(w, "%s%s  %s  %s%s\n", strings.Repeat("  ", depth), span, entry.Kind, header, at); err != nil {
				return err
			}
			if err := write(entry.Children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write(r.Entries, 0); err != nil {
		return err
	}
	if len(r.Entries) == 0 {
		if _, err := fmt.Fprintln(w, "(no indexed declarations)"); err != nil {
			return err
		}
	}
	if len(r.Diagnostics) > 0 {
		_, err := fmt.Fprintf(w, "%d graph diagnostic(s); see --json for details.\n", len(r.Diagnostics))
		return err
	}
	return nil
}
