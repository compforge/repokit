package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/compforge/repokit/toolkit/go/state"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorktreeCleanRepositoryDefaultsAndPartialOverrides(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	git("init", "-q")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "initial")
	path := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-linked")
	t.Cleanup(func() { _ = os.RemoveAll(path) })
	git("worktree", "add", "-b", "topic", path, "HEAD")
	if err = state.SaveWorktreePolicy(context.Background(), root, "", state.WorktreePolicy{MaxCount: 0, MaxPrepared: 0}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		want int
	}{{nil, 0}, {[]string{"--max-count", "1"}, 1}} {
		var out, stderr bytes.Buffer
		args := append([]string{"worktree", "clean", "--repo", root, "--dry-run", "--json"}, test.args...)
		code := Execute(context.Background(), args, nil, &out, &stderr)
		if code != 0 {
			t.Fatalf("%d %s", code, &stderr)
		}
		var report state.WorktreeCleanReport
		if err = json.Unmarshal(resultData(t, out.Bytes()), &report); err != nil {
			t.Fatal(err)
		}
		if report.RemainingCount != test.want {
			t.Fatalf("repository config overridden: %+v", report)
		}
	}
}

// +case=Inherited zero retention requires a single affirmative answer before removing a dirty checkout.
func TestZeroRetentionConfirmation(t *testing.T) {
	for _, global := range []bool{false, true} {
		ctx := context.Background()
		home, root := t.TempDir(), fixture(t)
		linked := filepath.Join(t.TempDir(), "topic")
		gitCommand(t, root, "worktree", "add", "-b", "topic", linked)
		put(t, linked, "notes", "unsaved")
		if err := state.SaveWorktreePolicy(ctx, root, home, state.WorktreePolicy{}); err != nil {
			t.Fatal(err)
		}
		if _, err := state.Observe(ctx, root, home, false); err != nil {
			t.Fatal(err)
		}
		args := []string{"worktree", "clean", "--repo", root, "--home", home}
		if global {
			args = []string{"clean", "--home", home}
		}
		for _, input := range []string{"n\n", "", "y\n"} {
			var out, stderr bytes.Buffer
			flags := append([]string{}, args...)
			if input == "y\n" {
				flags = append(flags, "--json")
			}
			code := Execute(ctx, flags, bytes.NewBufferString(input), &out, &stderr)
			if code == 0 || !bytes.Contains(append(out.Bytes(), stderr.Bytes()...), []byte("--yes")) {
				t.Fatalf("%s %s", out.String(), stderr.String())
			}
			if _, err := os.Stat(filepath.Join(linked, "notes")); err != nil {
				t.Fatal(err)
			}
		}
		var out, stderr bytes.Buffer
		if global {
			args = append(args, "--yes", "--json")
		}
		if code := Execute(ctx, args, bytes.NewBufferString("yes\n"), &out, &stderr); code != 0 {
			t.Fatalf("%s %s", out.String(), stderr.String())
		}
		if _, err := os.Stat(linked); !os.IsNotExist(err) {
			t.Fatalf("checkout not removed: %v", err)
		}
	}
}

func TestGlobalCleanExplicitZeroLimitsRequireConfirmation(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{"clean", "--home", t.TempDir(), "--max-count", "0", "--max-prepared", "0", "--json"}
	if code := Execute(t.Context(), args, nil, &out, &stderr); code != 2 || !bytes.Contains(out.Bytes(), []byte("--yes")) {
		t.Fatalf("exit %d: %s %s", code, &out, &stderr)
	}
}

func TestWorktreeCleanUsageAndExecutionExitCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, test := range []struct {
		args []string
		code int
	}{
		{[]string{"worktree", "writer", "status", "--json"}, 2},
		{[]string{"worktree", "ensure", "topic", "--owner", "session"}, 2},
		{[]string{"worktree", "ensure", "topic", "--pid", "1"}, 2},
		{[]string{"worktree", "merge", "topic", "--owner", "session"}, 2},
		{[]string{"worktree", "clean", "--provider", "bitbucket"}, 2},
		{[]string{"worktree", "clean", "--repo", "/missing-repokit-checkout"}, 1},
		{[]string{"pr", "merge", "1"}, 2},
	} {
		var out, stderr bytes.Buffer
		if code := Execute(context.Background(), test.args, nil, &out, &stderr); code != test.code {
			t.Fatalf("%v: %d %s", test.args, code, &stderr)
		}
	}
}

func TestWorktreeObserveExplicitStateRoot(t *testing.T) {
	root := t.TempDir()
	state := t.TempDir()
	for _, args := range [][]string{{"init", "-qb", "main"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "initial"}, {"remote", "add", "origin", "https://github.com/owner/project.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	var out, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"worktree", "observe", "--repo", root, "--home", state, "--reconcile", "--json"}, nil, &out, &stderr); code != 0 {
		t.Fatalf("%d %s", code, &stderr)
	}
	var result map[string]string
	if err := json.Unmarshal(resultData(t, out.Bytes()), &result); err != nil {
		t.Fatal(err)
	}
	if result["directory"] != filepath.Join(state, "repositories", "github--owner--project") {
		t.Fatal(result)
	}
	if paths, err := filepath.Glob(filepath.Join(result["directory"], "clones", "*", "branches", "main", "branch.json")); err != nil || len(paths) != 1 {
		t.Fatal(err)
	}
}
