package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go/errs"
)

func overlapFixture(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := namedFixture(t, false)
	if err := os.Mkdir(filepath.Join(root, "greeting"), 0700); err != nil {
		t.Fatal(err)
	}
	writeMergeFile(t, root, "go.mod", "module example.org/demo\n\ngo 1.24\n")
	writeMergeFile(t, root, ".gitignore", ".worktrees/\n")
	writeMergeFile(t, root, "greeting/format.go", "package greeting\nfunc Format(prefix string, names ...string) string { return prefix }\n")
	writeMergeFile(t, root, "consumer.go", "package consumer\nimport \"example.org/demo/greeting\"\nfunc Message() string { return greeting.Format(\"Hi\") }\n")
	mergeGit(t, root, "add", ".")
	mergeGit(t, root, "commit", "-qm", "base")
	side := filepath.Join(root, ".worktrees", "side")
	mergeGit(t, root, "worktree", "add", "-qb", "topic", side, "HEAD")
	return root, side
}

// +case=Git can merge a changed signature and its changed caller cleanly. Dependency evidence identifies the interaction in either order.
func TestOverlapDependency(t *testing.T) {
	root, side := overlapFixture(t)
	base := strings.TrimSpace(mergeGit(t, root, "rev-parse", "HEAD"))
	writeMergeFile(t, side, "greeting/format.go", "package greeting\nfunc Format(prefix string) string { return prefix }\n")
	mergeGit(t, side, "commit", "-qam", "change signature")
	writeMergeFile(t, root, "consumer.go", "package consumer\nimport \"example.org/demo/greeting\"\nfunc Message() string { return greeting.Format(\"Hi\",\"Ada\") }\n")
	idx := mergeFile(t, root, ".git/index")
	for _, names := range [][]string{{"primary", "side"}, {"side", "primary"}} {
		r, err := Overlap(context.Background(), side, names...)
		if err != nil || len(r.Pairs) != 1 {
			t.Fatal(r, err)
		}
		p := r.Pairs[0]
		if p.Left != names[0] || p.Base != base || len(p.Files) != 0 || len(p.Dependencies) != 1 || p.LeftSnapshot == "" || p.RightSnapshot == "" {
			t.Fatalf("%+v", r)
		}
		d := p.Dependencies[0]
		if d.From != "side" || d.Source != "greeting/format.go" || d.Affected != "consumer.go" || d.Confidence == "" || len(d.DependencyPath) == 0 {
			t.Fatal(d)
		}
	}
	if mergeFile(t, root, ".git/index") != idx {
		t.Fatal("analysis modified index")
	}
}

func TestOverlapFilesAndSymbols(t *testing.T) {
	root, side := overlapFixture(t)
	third := filepath.Join(root, ".worktrees", "other")
	mergeGit(t, root, "worktree", "add", "-qb", "second", third, "HEAD")
	writeMergeFile(t, side, "consumer.go", "package consumer\nimport \"example.org/demo/greeting\"\nfunc Message() string { return greeting.Format(\"A\") }\n")
	mergeGit(t, side, "add", "consumer.go")
	writeMergeFile(t, root, "consumer.go", "package consumer\nimport \"example.org/demo/greeting\"\nfunc Message() string { return greeting.Format(\"B\") }\n")
	writeMergeFile(t, root, "new.go", "package consumer\n")
	writeMergeFile(t, side, "new.go", "package consumer\nconst B = 2\n")
	r, err := Overlap(context.Background(), root)
	if err != nil || len(r.Worktrees) != 3 || len(r.Pairs) != 3 {
		t.Fatal(r, err)
	}
	found := false
	for _, p := range r.Pairs {
		if p.Left == "other" || p.Right == "other" {
			if len(p.Files)+len(p.Dependencies) > 0 {
				t.Fatal(p)
			}
			continue
		}
		found = true
		if len(p.Files) != 2 || p.Files[0].Path != "consumer.go" || p.Files[1].Path != "new.go" || !slices.Equal(p.Files[0].Hunks, []BaseRange{{Start: 3, Count: 1}}) || !strings.Contains(strings.Join(p.Files[0].Symbols, ","), "Message") {
			t.Fatalf("%+v", r)
		}
	}
	if !found {
		t.Fatal(r)
	}
	r, err = Overlap(context.Background(), root, "other", "side")
	if err != nil || len(r.Pairs) != 1 || r.Pairs[0].Left != "other" || r.Pairs[0].Right != "side" || len(r.Pairs[0].Files) > 0 {
		t.Fatal(r, err)
	}
}

func TestOverlapRanges(t *testing.T) {
	left := []BaseRange{{1, 3}, {6, 0}, {9, 1}, {12, 2}}
	right := []BaseRange{{2, 1}, {3, 2}, {6, 0}, {8, 1}, {13, 3}}
	if got := intersectRanges(left, right); !slices.Equal(got, []BaseRange{{2, 1}, {3, 1}, {6, 0}, {13, 1}}) {
		t.Fatal(got)
	}
}

func TestOverlapGapsAndSelection(t *testing.T) {
	root, side := mergeFixture(t)
	for _, names := range [][]string{{"primary"}, {"side", "side"}, {"missing", "primary"}} {
		if _, err := Overlap(context.Background(), root, names...); err == nil {
			t.Fatal(names)
		}
	}
	writeMergeFile(t, root, "b", "ours\n")
	writeMergeFile(t, side, "b", "theirs\n")
	r, err := Overlap(context.Background(), root)
	if err != nil || r.Complete || len(r.Diagnostics) == 0 || len(r.Pairs) != 1 || r.Pairs[0].Complete || len(r.Pairs[0].Files) != 1 {
		t.Fatal(r, err)
	}
	if err = os.Rename(side, side+"-moved"); err != nil {
		t.Fatal(err)
	}
	_, err = Overlap(context.Background(), root)
	var problem *errs.Error
	if !errors.As(err, &problem) || problem.Code != "worktree.overlap_checkout" {
		t.Fatal(err)
	}
}

// +case=Edits to different lines of the same function share a symbol but have no common changed line.
func TestOverlapDisjointLines(t *testing.T) {
	root, side := overlapFixture(t)
	base := "package consumer\nfunc Message() string {\n a := \"hello\"\n b := \"world\"\n return a+b\n}\n"
	writeMergeFile(t, root, "consumer.go", base)
	mergeGit(t, root, "commit", "-qam", "shared function")
	left := filepath.Join(root, ".worktrees", "left")
	right := filepath.Join(root, ".worktrees", "right")
	mergeGit(t, root, "worktree", "add", "-qb", "left", left, "HEAD")
	mergeGit(t, root, "worktree", "add", "-qb", "right", right, "HEAD")
	writeMergeFile(t, left, "consumer.go", strings.Replace(base, "hello", "hola", 1))
	writeMergeFile(t, right, "consumer.go", strings.Replace(base, "world", "mundo", 1))
	r, err := Overlap(context.Background(), side, "left", "right")
	if err != nil || len(r.Pairs) != 1 || len(r.Pairs[0].Files) != 1 {
		t.Fatal(r, err)
	}
	f := r.Pairs[0].Files[0]
	if len(f.Hunks) != 0 || !strings.Contains(strings.Join(f.Symbols, ","), "Message") {
		t.Fatal(f)
	}
}

func TestOverlapRenameAndDeletion(t *testing.T) {
	root, side := overlapFixture(t)
	mergeGit(t, root, "mv", "consumer.go", "renamed.go")
	if err := os.Remove(filepath.Join(side, "consumer.go")); err != nil {
		t.Fatal(err)
	}
	r, err := Overlap(context.Background(), root)
	if err != nil || len(r.Pairs) != 1 || len(r.Pairs[0].Files) != 1 || r.Pairs[0].Files[0].Path != "consumer.go" {
		t.Fatal(r, err)
	}
}
