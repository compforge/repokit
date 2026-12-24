package worktree

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/git/commit"
	repogit "github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/candidate"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	gitworktree "github.com/compforge/repokit/toolkit/go/internal/git/worktree"
	"github.com/compforge/repokit/toolkit/go/state"
)

type MergeOptions struct {
	Selection          commit.Selection // Defaults to tracked.
	ExpectedSourceTree string           // Optional full tree ID for the selected source content.
	Owner              string           // Required for writes when the target has an active writer.
	DryRun             bool
}

type MergeInput struct {
	Checkout string `json:"checkout"`
	commit.Intent
}

type MergeReport struct {
	Source         MergeInput `json:"source"`
	Target         MergeInput `json:"target"`
	Status         string     `json:"status"`
	Tree           string     `json:"tree,omitempty"`
	Paths          []string   `json:"paths"`
	Conflicts      []string   `json:"conflicts"`
	WriteAttempted bool       `json:"writeAttempted"`
	Applied        bool       `json:"applied"`
}

// Merge combines selected source changes with the target's current tracked working files.
// +spec=Both checkouts must share a clone and HEAD. An optional tree ID pins only the selected source content.
// +spec=Dry runs and conflicts leave working files untouched. Writes preserve both indexes, HEADs and source files.
// +link=component://docs/worktrees.md
func Merge(ctx context.Context, repo, name string, options MergeOptions) (r MergeReport, err error) {
	r.Status = "blocked"
	r.Paths, r.Conflicts = []string{}, []string{}
	defer func() {
		err = errs.Wrap(err, "worktree.merge_failed", "worktree.merge", repo)
		slog.InfoContext(ctx, "Worktree merge", "dry_run", options.DryRun, "target", repo, "source", name, "status", r.Status, "attempted", r.WriteAttempted, "failed", err != nil)
	}()
	if options.ExpectedSourceTree != "" && !repogit.ValidObjectID(options.ExpectedSourceTree) {
		return r, &errs.Error{Code: "worktree.invalid_argument", Message: "expected source tree must be a full Git object ID"}
	}
	target, path, err := namedCheckout(ctx, repo, name)
	if err != nil {
		return r, err
	}
	unlock, err := repogit.AcquireLease(ctx, filepath.Join(target.CommonDir, "repokit-worktrees.lock"))
	if err != nil {
		return r, err
	}
	defer unlock()
	source, err := mergeSource(ctx, target, path)
	if err != nil {
		return r, err
	}
	dir, err := os.MkdirTemp(target.GitDir, "repokit-merge-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(dir)
	for _, info := range []gitworktree.CheckoutInfo{source, target} {
		lock := filepath.Join(info.GitDir, "index.lock")
		f, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return r, e
		}
		defer os.Remove(lock)
		if e = f.Close(); e != nil {
			return r, e
		}
	}
	selection := options.Selection
	if selection.Mode == "" {
		selection.Mode = "tracked"
	}
	src, err := candidate.Prepare(ctx, source, filepath.Join(dir, "source-index"), selection)
	if err != nil {
		return r, errs.Wrap(err, "worktree.merge_source", "worktree.merge.source", path)
	}
	r.Source = MergeInput{path, src.Intent}
	if options.ExpectedSourceTree != "" && src.Tree != options.ExpectedSourceTree {
		return r, &errs.Error{Code: "worktree.merge_changed", Message: fmt.Sprintf("source tree mismatch: expected %s, got %s", options.ExpectedSourceTree, src.Tree), Subject: path, Hint: "Check the source selection and confirm its current contents before merging."}
	}
	index := filepath.Join(dir, "index")
	dst, err := candidate.Prepare(ctx, target, index, commit.Selection{Mode: "tracked"})
	if err != nil {
		return r, err
	}
	r.Target = MergeInput{target.Root, dst.Intent}
	if src.Head == "unborn" || src.Head != dst.Head {
		return r, &errs.Error{Code: "worktree.merge_base", Message: "source and target must have the same committed HEAD"}
	}
	for _, change := range src.Changes {
		if change.OldMode == "160000" || change.NewMode == "160000" {
			return r, &errs.Error{Code: "worktree.merge_gitlink", Message: "cannot merge a changed submodule", Subject: change.Path}
		}
	}
	run := func(args ...string) command.Result {
		return command.RunIndex(ctx, target.Root, index, 2*time.Minute, args...)
	}
	if err = r.preview(run); err != nil {
		return r, err
	}
	if options.DryRun {
		r.Status = "ready"
		return r, nil
	}
	writer, err := state.CheckoutWriterState(ctx, target.Root, "status", "", 0, 0)
	if err != nil {
		return r, err
	}
	if (writer.Writer != nil && writer.Writer.Owner != options.Owner) || (writer.Writer == nil && options.Owner != "") {
		return r, &errs.Error{Code: "worktree.merge_writer", Message: "target writer does not match the supplied owner"}
	}
	if len(r.Paths) > 0 {
		r.WriteAttempted = true
		result := run("read-tree", "-m", "-u", "--no-recurse-submodules", dst.Tree, r.Tree)
		if result.Err == nil {
			result = run("diff-files", "--quiet", "--ignore-submodules=all", "--")
		}
		if result.Err != nil {
			r.Status = "unknown"
			return r, &errs.Error{Code: "worktree.merge_unknown", Message: "could not confirm working tree update", Cause: result.Err, Uncertain: true, Hint: "Inspect the target paths before retrying."}
		}
	}
	r.Status = "applied"
	r.Applied = true
	return r, nil
}

func (r *MergeReport) preview(run func(...string) command.Result) error {
	result := run("merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "--merge-base="+r.Target.Head, r.Target.Tree, r.Source.Tree)
	tree, paths, ok := strings.Cut(result.Stdout, "\x00")
	if result.ExitCode == 1 && !result.Uncertain && ok && repogit.ValidObjectID(tree) {
		r.Status = "conflicted"
		if paths != "" {
			r.Conflicts = strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00")
		}
		return &errs.Error{Code: "worktree.merge_conflict", Message: "Git could not merge the selected changes cleanly"}
	}
	if result.Err != nil {
		return result.Err
	}
	if !ok || !repogit.ValidObjectID(tree) || paths != "" {
		return fmt.Errorf("invalid merge-tree response")
	}
	diff := run("diff-tree", "--no-renames", "--raw", "-z", "-r", r.Target.Tree, tree, "--")
	if diff.Err != nil {
		return diff.Err
	}
	if diff.Stdout != "" {
		changes, err := candidate.ParseChanges(diff.Stdout)
		if err != nil {
			return err
		}
		for _, change := range changes {
			r.Paths = append(r.Paths, change.Path)
			if err = checkMergePath(r.Target.Checkout, change); err != nil {
				return err
			}
		}
		flags := run("ls-files", "-v", "-z")
		if flags.Err != nil {
			return flags.Err
		}
		for entry := range strings.SplitSeq(flags.Stdout, "\x00") {
			if len(entry) > 2 && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
				return &errs.Error{Code: "worktree.merge_blocked", Message: "target has skip-worktree or assume-unchanged entries", Subject: entry[2:]}
			}
		}
		if check := run("read-tree", "-n", "-m", "-u", "--no-recurse-submodules", r.Target.Tree, tree); check.Err != nil {
			return &errs.Error{Code: "worktree.merge_blocked", Message: "target working files prevent a safe update", Cause: check.Err}
		}
	}
	r.Tree = tree
	return nil
}

func mergeSource(ctx context.Context, target gitworktree.CheckoutInfo, path string) (gitworktree.CheckoutInfo, error) {
	entries, err := gitworktree.ListWorktrees(ctx, target.Root)
	if err != nil {
		return gitworktree.CheckoutInfo{}, err
	}
	registered := func(path string) bool {
		return slices.ContainsFunc(entries, func(e gitworktree.WorktreeEntry) bool { return e.Path == path && !e.Prunable && e.Branch != "" })
	}
	if path == target.Root || !registered(path) || !registered(target.Root) {
		return gitworktree.CheckoutInfo{}, &errs.Error{Code: "worktree.merge_checkout", Message: "select two distinct registered checkouts on local branches"}
	}
	source, err := gitworktree.Local(ctx, path)
	if err != nil {
		return gitworktree.CheckoutInfo{}, err
	}
	current, err := gitworktree.Local(ctx, target.Root)
	if err != nil {
		return gitworktree.CheckoutInfo{}, err
	}
	if source.Root != path || !source.Linked || source.CommonDir != target.CommonDir || source.GitDir == target.GitDir || current.Root != target.Root || current.GitDir != target.GitDir || current.CommonDir != target.CommonDir {
		return gitworktree.CheckoutInfo{}, &errs.Error{Code: "worktree.merge_checkout", Message: "checkout identity or clone does not match registration"}
	}

	return source, nil
}

// +rule=Git may replace ignored files during checkout. Check additions and every parent without following symlinks.
func checkMergePath(root string, change commit.Change) error {
	top, _, _ := strings.Cut(change.Path, "/")
	if strings.EqualFold(top, ".worktrees") {
		return &errs.Error{Code: "worktree.merge_path", Message: "cannot update the managed worktree directory", Subject: change.Path}
	}
	if change.OldMode != "000000" {
		return nil
	}
	path := root
	for part := range strings.SplitSeq(change.Path, "/") {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || path == filepath.Join(root, change.Path) {
			return &errs.Error{Code: "worktree.merge_blocked", Message: "an existing target path blocks a new file", Subject: path}
		}
	}
	return nil
}
