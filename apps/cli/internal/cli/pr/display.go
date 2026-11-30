package pr

import (
	"fmt"
	"io"

	"github.com/compforge/repokit/toolkit/go/forge"
	"github.com/compforge/repokit/toolkit/go/forge/comment"
)

func displayComment(w io.Writer, c comment.Comment) {
	fmt.Fprintf(w, "\nComment %s by %s (%s); resolution=%s\n", c.ID, c.Author, c.CreatedAt, c.Resolution)
	if c.ReplyToID != "" {
		fmt.Fprintf(w, "Reply to %s\n", c.ReplyToID)
	}
	if a := c.Anchor; a != nil {
		fmt.Fprintf(w, "%s @ %s (%s)", a.Path, a.Revision, a.Side)
		if a.Line != nil {
			fmt.Fprintf(w, ":%d", *a.Line)
		} else if a.OriginalLine != nil {
			fmt.Fprintf(w, "; original line %d @ %s", *a.OriginalLine, a.OriginalRevision)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, c.Body)
}

func displayDetails(w io.Writer, value forge.PullRequestDetails) {
	if value.MergedAt != "" {
		fmt.Fprintf(w, "Merged at %s\n", value.MergedAt)
	}
	if value.MergeCommitSHA != "" {
		fmt.Fprintf(w, "Merge commit %s\n", value.MergeCommitSHA)
	}
	if value.Commits != nil {
		fmt.Fprintf(w, "Commits (%d)\n", len(*value.Commits))
		for _, commit := range *value.Commits {
			fmt.Fprintf(w, "  %s  %s\n", commit.SHA, commit.Title)
		}
	}
	if value.Checks != nil {
		fmt.Fprintf(w, "Checks (%d)\n", len(*value.Checks))
		for _, check := range *value.Checks {
			fmt.Fprintf(w, "  %s  %s", check.Name, check.Status)
			if check.Conclusion != "" {
				fmt.Fprintf(w, " (%s)", check.Conclusion)
			}
			if check.URL != "" {
				fmt.Fprintf(w, "  %s", check.URL)
			}
			fmt.Fprintln(w)
		}
	}
}
