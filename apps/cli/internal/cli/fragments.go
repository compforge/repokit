package cli

import (
	"fmt"
	"io"
	"strings"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go"
)

func writeFragments(w io.Writer, r repokit.FragmentReport, structured bool) error {
	if structured {
		return cmdutil.JSON(w, r)
	}
	cmdutil.Record(w, r)
	// A file type change can delete and add the same path in one patch.
	type fileKey struct {
		path    string
		deleted bool
	}
	byFile := make(map[fileKey][]repokit.Fragment)
	for _, f := range r.Fragments {
		key := fileKey{f.Path, f.Status == "deleted"}
		byFile[key] = append(byFile[key], f)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Diff -> Fragment: %d files, %d fragments, complete=%t\n", len(r.Changes), len(r.Fragments), r.Complete)
	for _, ch := range r.Changes {
		fmt.Fprintf(&b, "\nFile %s (+%d -%d)\n", ch.Path(), ch.Insertions, ch.Deletions)
		if len(ch.Tags) > 0 {
			fmt.Fprintf(&b, "  tags: %v\n", ch.Tags)
		}
		for _, f := range byFile[fileKey{ch.Path(), ch.IsDeleted}] {
			counts := f.Counts()
			fmt.Fprintf(&b, "  %s [before=%v after=%v] +%d -%d\n", f.ID, counts.Before, counts.After, f.Insertions, f.Deletions)
			for side, anchors := range [][]repokit.SourceElement{f.Before, f.After} {
				label := "before"
				if side == 1 {
					label = "after"
				}
				for _, a := range anchors {
					fmt.Fprintf(&b, "    %s: %s %s:%d-%d %s\n", label, a.Kind, a.Path, a.Span.Start, a.Span.End, a.Name)
				}
			}
			if len(f.Before) == 0 && len(f.After) == 0 {
				b.WriteString("    unbound edits (retained)\n")
			}
		}
	}
	for _, d := range r.Diagnostics {
		fmt.Fprintf(&b, "Gap %s %s: %s\n", d.Code, d.Path, d.Message)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
