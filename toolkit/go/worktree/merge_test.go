package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/git/commit"
	"github.com/compforge/repokit/toolkit/go/state"
)

func mergeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatal(args, string(out), err)
	}
	return string(out)
}

func writeMergeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func mergeFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mergeFixture(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := namedFixture(t, false)
	writeMergeFile(t, root, ".gitignore", ".worktrees/\n")
	writeMergeFile(t, root, "a", "first\n2\n3\n4\nlast\n")
	writeMergeFile(t, root, "b", "old\n")
	mergeGit(t, root, "add", ".")
	mergeGit(t, root, "commit", "-qm", "base")
	other := filepath.Join(root, ".worktrees", "side")
	mergeGit(t, root, "worktree", "add", "-qb", "topic", other, "HEAD")
	return root, other
}

func wantMergeError(t *testing.T, r MergeReport, err error, code string) {
	t.Helper()
	var problem *errs.Error
	if !errors.As(err, &problem) || problem.Code != code || r.WriteAttempted || r.Applied {
		t.Fatalf("want %s, got %+v %v", code, r, err)
	}
}

// +case=Non-overlapping edits to one file merge without disturbing partial staging, either HEAD, or the source.
func TestMergeWorkingTrees(t *testing.T) {
	root, other := mergeFixture(t)
	ctx := context.Background()
	writeMergeFile(t, root, "a", "staged only\n")
	mergeGit(t, root, "add", "a")
	writeMergeFile(t, root, "a", "target\n2\n3\n4\nlast\n")
	writeMergeFile(t, other, "a", "first\n2\n3\n4\nsource\n")
	writeMergeFile(t, other, "ignored-by-tracked", "new")
	targetIndex := mergeFile(t, root, ".git/index")
	sourceIndex := mergeFile(t, root, ".git/worktrees/side/index")
	head := mergeGit(t, root, "rev-parse", "HEAD")
	p, err := Merge(ctx, root, "side", MergeOptions{DryRun: true})
	if err != nil || p.Status != "ready" || p.Source.Tree == "" || p.Tree == "" || !slices.Equal(p.Paths, []string{"a"}) || p.WriteAttempted || mergeFile(t, root, "a") != "target\n2\n3\n4\nlast\n" {
		t.Fatal(p, err)
	}
	r, err := Merge(ctx, root, "side", MergeOptions{})
	if err != nil || !r.Applied || !r.WriteAttempted || r.Tree != p.Tree {
		t.Fatal(r, err)
	}
	if mergeFile(t, root, "a") != "target\n2\n3\n4\nsource\n" || mergeFile(t, other, "a") != "first\n2\n3\n4\nsource\n" || mergeFile(t, root, ".git/index") != targetIndex || mergeFile(t, root, ".git/worktrees/side/index") != sourceIndex || mergeGit(t, root, "rev-parse", "HEAD") != head || mergeGit(t, other, "rev-parse", "HEAD") != head {
		t.Fatal("unexpected content, HEAD or index change")
	}
	if _, err = os.Stat(filepath.Join(root, "ignored-by-tracked")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	p, err = Merge(ctx, root, "side", MergeOptions{})
	if err != nil || !p.Applied || p.WriteAttempted || len(p.Paths) > 0 {
		t.Fatal(p, err)
	}
}

// +case=Conflicts never write Git's conflict-marker tree to the target.
func TestMergeConflict(t *testing.T) {
	root, other := mergeFixture(t)
	writeMergeFile(t, root, "b", "ours\n")
	writeMergeFile(t, other, "b", "theirs\n")
	r, err := Merge(context.Background(), root, "side", MergeOptions{})
	wantMergeError(t, r, err, "worktree.merge_conflict")
	if r.Tree != "" || r.Status != "conflicted" || !slices.Equal(r.Conflicts, []string{"b"}) || mergeFile(t, root, "b") != "ours\n" || mergeFile(t, other, "b") != "theirs\n" || mergeGit(t, root, "ls-files", "-u") != "" {
		t.Fatal(r)
	}
}

// +case=The source tree is independently verifiable while the target may already contain other contributions.
func TestMergeSourceTreeAndWriter(t *testing.T) {
	root, other := mergeFixture(t)
	ctx := context.Background()
	writeMergeFile(t, other, "b", "incoming\n")
	source, err := commit.Plan(ctx, other, commit.Selection{Mode: "tracked"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = state.CheckoutWriterState(ctx, root, "claim", "owner", 0, time.Minute); err != nil {
		t.Fatal(err)
	}
	preview, err := Merge(ctx, root, "side", MergeOptions{DryRun: true, ExpectedSourceTree: source.Tree})
	if err != nil || preview.Source.Tree != source.Tree || preview.Applied || preview.WriteAttempted {
		t.Fatal(preview, err)
	}
	for _, owner := range []string{"", "other"} {
		r, e := Merge(ctx, root, "side", MergeOptions{Owner: owner})
		wantMergeError(t, r, e, "worktree.merge_writer")
	}
	writeMergeFile(t, other, "b", "later\n")
	for _, dryRun := range []bool{true, false} {
		r, e := Merge(ctx, root, "side", MergeOptions{DryRun: dryRun, Owner: "owner", ExpectedSourceTree: source.Tree})
		wantMergeError(t, r, e, "worktree.merge_changed")
		if r.Source.Tree == "" || r.Source.Tree == source.Tree || mergeFile(t, root, "b") != "old\n" {
			t.Fatal(r)
		}
	}
	writeMergeFile(t, other, "b", "incoming\n")
	writeMergeFile(t, root, "a", "another contribution\n")
	mergeGit(t, root, "add", "a")
	r, e := Merge(ctx, root, "side", MergeOptions{Owner: "owner", ExpectedSourceTree: source.Tree})
	if e != nil || !r.Applied || r.Tree == preview.Tree || mergeFile(t, root, "b") != "incoming\n" || mergeFile(t, root, "a") != "another contribution\n" {
		t.Fatal(r, e)
	}
}

// +case=New binary paths require selection. A late untracked or ignored collision blocks the whole update.
func TestMergeFiles(t *testing.T) {
	root, other := mergeFixture(t)
	ctx := context.Background()
	file := "literal [1].bin"
	writeMergeFile(t, other, file, "a\x00b")
	if err := os.Remove(filepath.Join(other, "b")); err != nil {
		t.Fatal(err)
	}
	sel := commit.Selection{Mode: "files", Paths: []string{file, "b"}}
	p, err := Merge(ctx, root, "side", MergeOptions{Selection: sel, DryRun: true})
	if err != nil || len(p.Paths) != 2 {
		t.Fatal(p, err)
	}
	writeMergeFile(t, root, file, "keep")
	for _, ignore := range []string{"", "*.bin\n"} {
		writeMergeFile(t, root, ".gitignore", ".worktrees/\n"+ignore)
		r, e := Merge(ctx, root, "side", MergeOptions{Selection: sel})
		wantMergeError(t, r, e, "worktree.merge_blocked")
		if mergeFile(t, root, file) != "keep" || mergeFile(t, root, "b") != "old\n" {
			t.Fatal("overwrote target")
		}
	}
	if err = os.Remove(filepath.Join(root, file)); err != nil {
		t.Fatal(err)
	}
	writeMergeFile(t, root, ".gitignore", ".worktrees/\n")
	r, err := Merge(ctx, root, "side", MergeOptions{Selection: sel})
	if err != nil || !r.Applied || mergeFile(t, root, file) != "a\x00b" {
		t.Fatal(r, err)
	}
	if _, err = os.Stat(filepath.Join(root, "b")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestMergeCheckoutBoundaries(t *testing.T) {
	root, other := mergeFixture(t)
	for _, repo := range []string{other, root} {
		name := "side"
		if repo == root {
			name = "missing"
		}
		r, e := Merge(context.Background(), repo, name, MergeOptions{})
		wantMergeError(t, r, e, "worktree.merge_checkout")
	}
	mergeGit(t, other, "commit", "--allow-empty", "-qm", "different base")
	r, e := Merge(context.Background(), root, "side", MergeOptions{})
	wantMergeError(t, r, e, "worktree.merge_base")
}
