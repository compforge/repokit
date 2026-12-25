package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func retentionFixture(t *testing.T) (string, func(string, bool) string) {
	root, git := worktreeFixture(t)
	for name, data := range map[string]string{".gitignore": "node_modules/\n.private/\n", "package.json": "{\"name\":\"fixture\"}", "package-lock.json": "{}"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	create := func(name string, prepared bool) string {
		path := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-"+name)
		t.Cleanup(func() { _ = os.RemoveAll(path) })
		if result := AddWorktree(context.Background(), root, path, "HEAD", AddWorktreeOptions{Branch: name}); result.Err != nil {
			t.Fatal(result.Err)
		}
		if prepared {
			dir := filepath.Join(path, "node_modules")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".repokit-dependencies.json"), []byte(`{"manager":"npm","fingerprint":"owned"}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	return root, create
}

// +case=Automatic maintenance skips in-budget inspections. Explicit clean still reports checkout protections.
func TestAutomaticMaintenanceWithinCapacity(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	root, create := retentionFixture(t)
	path := create("recent", true)
	fixtureGit(t, root, "worktree", "lock", path)
	opts := WorktreeCleanOptions{AutomaticBudget: time.Minute, Policy: &WorktreePolicy{MaxCount: 1, MaxPrepared: 1}}
	report, err := CleanWorktrees(t.Context(), root, opts)
	if err != nil || len(report.Actions) != 0 || report.BeforeCount != 1 || report.RemainingCount != 1 || report.RemainingPrepared != nil {
		t.Fatal(report, err)
	}
	opts.AutomaticBudget = 0
	report, err = CleanWorktrees(t.Context(), root, opts)
	if err != nil || len(report.Actions) != 1 || report.Actions[0].Reason != "locked" {
		t.Fatal(report, err)
	}
}

// +case=A sweep deadline preserves a completed removal and leaves the next candidate for explicit clean.
func TestAutomaticMaintenanceBudget(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	root, create := retentionFixture(t)
	first := create("first", false)
	second := create("second", false)
	create("retained", false)
	onWorktreeAction(t, func(ctx context.Context, _ slog.Record) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing sweep deadline")
		}
		<-ctx.Done()
	})
	opts := WorktreeCleanOptions{AutomaticBudget: 2 * time.Second, Policy: &WorktreePolicy{MaxCount: 1, MaxPrepared: 1}}
	report, err := CleanWorktrees(t.Context(), root, opts)
	if !errors.Is(err, context.DeadlineExceeded) || report.RemainingCount != 2 || report.OverCount != 1 || len(report.Actions) != 1 || report.Actions[0].Path != first || report.Actions[0].Status != "completed" {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatal(err)
	}
}

// +case=Release counts regular files once, skips symlink targets and leaves unrelated Git observations intact.
func TestReleaseSizeAndObservation(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	root, create := retentionFixture(t)
	path := create("prepared", true)
	bin := filepath.Join(path, "node_modules")
	if err := os.WriteFile(filepath.Join(bin, "content"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "package.json"), filepath.Join(bin, "link")); err != nil {
		t.Fatal(err)
	}
	before, err := LoadBranch(t.Context(), root, "prepared", "", time.Hour)
	if err != nil || before == nil {
		t.Fatal(before, err)
	}
	opts := WorktreeCleanOptions{DryRun: true, Policy: &WorktreePolicy{MaxCount: 1}}
	preview, err := CleanWorktrees(t.Context(), root, opts)
	if err != nil || len(preview.Actions) != 1 || preview.Actions[0].EstimatedBytes <= 6 {
		t.Fatal(preview, err)
	}
	opts.DryRun = false
	report, err := CleanWorktrees(t.Context(), root, opts)
	if err != nil || len(report.Errors) != 0 || len(report.Actions) != 1 || report.Actions[0].EstimatedBytes != preview.Actions[0].EstimatedBytes {
		t.Fatal(report, err)
	}
	after, err := LoadBranch(t.Context(), root, "prepared", "", time.Hour)
	if err != nil || after == nil || after.ObservedAt != before.ObservedAt {
		t.Fatal(after, err)
	}
	if _, err := os.Stat(filepath.Join(root, "package.json")); err != nil {
		t.Fatal(err)
	}
}

// +case=When all linked checkouts fit, cleanup needs neither their creation records nor a Depot inventory.
func TestRetentionWithinPreparedWindow(t *testing.T) {
	root, create := retentionFixture(t)
	path := create("recent", true)
	info, err := Checkout(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info.GitDir, "repokit-created.json"), []byte("unreadable date"), 0600); err != nil {
		t.Fatal(err)
	}
	policy := WorktreePolicy{MaxCount: 1, MaxPrepared: 1}
	report, err := CleanWorktrees(t.Context(), root, WorktreeCleanOptions{Policy: &policy})
	if err != nil || len(report.Errors) != 0 || len(report.Actions) != 0 || report.RemainingCount != 1 || report.RemainingPrepared != nil {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(filepath.Join(path, "node_modules")); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionProjectsBothLimitsAndMissingDatesOldest(t *testing.T) {
	root, create := retentionFixture(t)
	newest := create("new", true)
	old := create("old", true)
	middle := create("middle", true)
	info, err := Checkout(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(info.GitDir, "repokit-created.json")); err != nil {
		t.Fatal(err)
	}
	// Middle was created after new; give it an explicit older recorded date.
	info, err = Checkout(context.Background(), middle)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(info.GitDir, "repokit-created.json"), []byte(`{"version":1,"created_at":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	policy := WorktreePolicy{MaxCount: 2, MaxPrepared: 1}
	for _, dry := range []bool{true, false} {
		report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy, DryRun: dry})
		if err != nil || len(report.Errors) > 0 || report.RemainingCount != 2 || report.RemainingPrepared != nil {
			t.Fatalf("%+v %v", report, err)
		}
		if len(report.Actions) != 2 || report.Actions[0].Path != old || report.Actions[1].Path != middle {
			t.Fatal(report.Actions)
		}
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old checkout retained", err)
	}
	if _, err := os.Stat(filepath.Join(newest, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(middle, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("environment retained", err)
	}
	result := command.Run(context.Background(), root, time.Second, "rev-parse", "old")
	if result.Err != nil {
		t.Fatal("branch deleted", result.Err)
	}
}

// +case=Dirty contents do not block retention cleanup; current and explicitly locked checkouts remain pinned.
func TestDirtyCurrentAndLockedRetention(t *testing.T) {
	root, create := retentionFixture(t)
	dirty := create("dirty", true)
	current := create("current", true)
	locked := create("locked", true)
	if err := os.WriteFile(filepath.Join(dirty, "notes"), []byte("discard"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := command.Run(context.Background(), root, time.Second, "worktree", "lock", locked); result.Err != nil {
		t.Fatal(result.Err)
	}
	policy := WorktreePolicy{MaxCount: 0, MaxPrepared: 0}
	report, err := CleanWorktrees(context.Background(), current, WorktreeCleanOptions{Policy: &policy})
	if err != nil || len(report.Errors) > 0 || report.RemainingCount != 2 {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(dirty); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dirty checkout retained", err)
	}
	for _, path := range []string{root, current, filepath.Join(locked, "node_modules")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInterruptedEnvironmentOwnershipSurvivesMissingReceipt(t *testing.T) {
	root, create := retentionFixture(t)
	path := create("partial", true)
	directory := filepath.Join(path, "node_modules")
	info, err := Checkout(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(releaseJournal{"node_modules": directoryIdentity(stat)})
	if err = os.WriteFile(filepath.Join(info.GitDir, "repokit-releases.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(directory, ".repokit-dependencies.json")); err != nil {
		t.Fatal(err)
	}
	policy := WorktreePolicy{MaxCount: 1, MaxPrepared: 0}
	report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy})
	if err != nil || len(report.Errors) > 0 || *report.RemainingPrepared != 0 {
		t.Fatal(report, err)
	}
	if _, err = os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("release not resumed", err)
	}
}
func TestCreateWaitCancellationReturnsKnownFailure(t *testing.T) {
	root, _ := worktreeFixture(t)
	info, err := Checkout(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := repositoryLease(context.Background(), filepath.Join(info.CommonDir, "repokit-worktrees.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result := AddWorktree(ctx, root, filepath.Join(root, "blocked"), "HEAD", AddWorktreeOptions{Branch: "blocked"})
	if result.Err == nil || result.Uncertain {
		t.Fatalf("%+v", result)
	}
}

func TestCompletedReleaseJournalRecoveryPreservesDryRun(t *testing.T) {
	root, create := retentionFixture(t)
	path := create("completed", true)
	directory := filepath.Join(path, "node_modules")
	info, err := Checkout(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(info.GitDir, "repokit-releases.json")
	original := releaseJournal{"node_modules": directoryIdentity(stat)}
	if err := writeReleaseJournal(journalPath, original); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	policy := WorktreePolicy{MaxCount: 1, MaxPrepared: 0}
	for _, dry := range []bool{true, false} {
		report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy, DryRun: dry})
		if err != nil || len(report.Errors) > 0 {
			t.Fatal(report, err)
		}
		data, err := os.ReadFile(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		var journal releaseJournal
		if err := json.Unmarshal(data, &journal); err != nil {
			t.Fatal(err)
		}
		if (len(journal) == 1) != dry {
			t.Fatal(dry, journal)
		}
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pendingReleases(context.Background(), path, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(directory); err != nil {
		t.Fatal(err)
	}
}

// +case=An eligible worktree is removed whole with initialized submodules; both original repositories and parent branch refs survive. Dirty and untracked submodule contents do not block reclamation.
func TestCleanupRemovesWholeWorktree(t *testing.T) {
	source, sourceGit := worktreeFixture(t)
	if err := os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	sourceGit("add", ".")
	sourceGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "source")
	template, _ := worktreeFixture(t)
	fixtureGit(t, template, "-c", "protocol.file.allow=always", "submodule", "add", source, "deps/sub")
	fixtureGit(t, template, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qam", "module")
	for _, mode := range []string{"clean", "dirty", "untracked", "locked"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			t.Setenv("REPOKIT_HOME", home)
			root := t.TempDir()
			fixtureGit(t, root, "-c", "protocol.file.allow=always", "clone", "-q", "--recurse-submodules", template, ".")
			linked := filepath.Join(t.TempDir(), "whole")
			fixtureGit(t, root, "worktree", "add", "-qb", "whole", linked)
			fixtureGit(t, linked, "-c", "protocol.file.allow=always", "submodule", "update", "--init")
			info, err := Checkout(ctx, linked)
			if err != nil {
				t.Fatal(err)
			}
			head := fixtureGit(t, root, "rev-parse", "refs/heads/whole")
			switch mode {
			case "dirty", "untracked":
				name := "tracked.txt"
				if mode == "untracked" {
					name = "notes.txt"
				}
				if err := os.WriteFile(filepath.Join(linked, "deps/sub", name), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				fixtureGit(t, root, "config", "submodule.deps/sub.ignore", "all")
			case "locked":
				fixtureGit(t, root, "worktree", "lock", linked)
			}
			policy := WorktreePolicy{MaxCount: 0, MaxPrepared: 0}
			for _, dry := range []bool{true, false} {
				report, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{Home: home, Policy: &policy, DryRun: dry})
				if err != nil || len(report.Errors) != 0 {
					t.Fatal(report, err)
				}
				if len(report.Actions) != 1 {
					t.Fatal(report)
				}
				action := report.Actions[0]
				if mode != "locked" {
					expected := "completed"
					if dry {
						expected = "planned"
					}
					if action.Status != expected || action.DurationSeconds <= 0 || report.RemainingCount != 0 {
						t.Fatal(report)
					}
				} else if action.Status != "skipped" || report.RemainingCount != 1 {
					t.Fatal(report)
				}
				_, err = os.Stat(linked)
				if mode != "locked" && !dry {
					if !os.IsNotExist(err) {
						t.Fatal("checkout remains", err)
					}
					if _, err := os.Stat(info.GitDir); !os.IsNotExist(err) {
						t.Fatal("registration remains", err)
					}
				} else if err != nil {
					t.Fatal("protected or preview checkout removed", err)
				}
			}
			for _, path := range []string{source, root, filepath.Join(root, "deps/sub/tracked.txt")} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal("original repository removed", path, err)
				}
			}
			if fixtureGit(t, root, "rev-parse", "refs/heads/whole") != head {
				t.Fatal("branch changed")
			}
			if mode == "locked" {
				if result := RemoveWorktree(ctx, root, linked, RemoveWorktreeOptions{Home: home, Force: true}); result.Err == nil {
					t.Fatal("force bypassed explicit lock")
				}
				if _, err := os.Stat(linked); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// +case=Whole-checkout deletion does not depend on dependency receipts, ignored status, or environment validity; symlink targets remain untouched.
func TestCleanupDiscardsContentsWithoutEnvironmentInventory(t *testing.T) {
	template, _ := retentionFixture(t)
	for _, mode := range []string{"ignored", "staged", "unmanaged", "invalid_environment", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("REPOKIT_HOME", t.TempDir())
			root := t.TempDir()
			fixtureGit(t, root, "clone", "-q", template, ".")
			linked := filepath.Join(t.TempDir(), "discard")
			fixtureGit(t, root, "worktree", "add", "-qb", "discard", linked)
			outside := t.TempDir()
			sentinel := filepath.Join(outside, "keep")
			if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			policy := WorktreePolicy{MaxCount: 0, MaxPrepared: 0}
			switch mode {
			case "ignored":
				if err := os.Mkdir(filepath.Join(linked, ".private"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(linked, ".private", "local"), []byte("discard"), 0600); err != nil {
					t.Fatal(err)
				}
			case "staged":
				if err := os.WriteFile(filepath.Join(linked, "package.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := worktreeQuery(context.Background(), linked, "add", "package.json"); err != nil {
					t.Fatal(err)
				}
			case "unmanaged":
				if err := os.Mkdir(filepath.Join(linked, "node_modules"), 0700); err != nil {
					t.Fatal(err)
				}
			case "invalid_environment":
				if err := os.Mkdir(filepath.Join(linked, "not-ignored"), 0700); err != nil {
					t.Fatal(err)
				}
				policy.Outputs = []string{"not-ignored"}
			case "symlink":
				if err := os.Symlink(outside, filepath.Join(linked, "node_modules")); err != nil {
					t.Fatal(err)
				}
			}
			options := WorktreeCleanOptions{Policy: &policy}
			for _, dry := range []bool{true, false} {
				options.DryRun = dry
				report, err := CleanWorktrees(context.Background(), root, options)
				if err != nil || len(report.Errors) != 0 || report.RemainingCount != 0 {
					t.Fatal(report, err)
				}
				if len(report.Actions) != 1 || report.Actions[0].Action != "remove_worktree" {
					t.Fatal(report)
				}
				_, err = os.Stat(linked)
				if dry && err != nil || !dry && !os.IsNotExist(err) {
					t.Fatal("unexpected checkout existence", dry, err)
				}
			}
			if _, err := os.Stat(sentinel); err != nil {
				t.Fatal("symlink destination removed", err)
			}
			if _, err := worktreeQuery(context.Background(), root, "rev-parse", "refs/heads/discard"); err != nil {
				t.Fatal("branch deleted", err)
			}
		})
	}
}

// +case=A protected newest checkout participates in both retention windows; old environments can be released without deleting retained checkouts.
func TestRetentionProtectedNewestKeepsCreationOrder(t *testing.T) {
	root, create := retentionFixture(t)
	old := create("old", true)
	middle := create("middle", true)
	newest := create("newest", true)
	policy := WorktreePolicy{MaxCount: 2, MaxPrepared: 1}
	report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy, ProtectedPaths: []string{newest}, SkipBusy: true})
	if err != nil || len(report.Errors) > 0 || report.RemainingCount != 2 || report.RemainingPrepared != nil {
		t.Fatalf("%+v %v", report, err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old checkout retained", err)
	}
	if _, err := os.Stat(filepath.Join(middle, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old environment retained", err)
	}
	if _, err := os.Stat(filepath.Join(newest, "node_modules")); err != nil {
		t.Fatal(err)
	}
}

// +case=Automatic cleanup does not wait behind a lifecycle lease or remove anything while it is held.
func TestRetentionSkipBusy(t *testing.T) {
	root, create := retentionFixture(t)
	path := create("topic", false)
	info, err := Checkout(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := repositoryLease(context.Background(), filepath.Join(info.CommonDir, "repokit-worktrees.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	policy := WorktreePolicy{}
	report, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{Policy: &policy, SkipBusy: true})
	if err == nil || ctx.Err() != nil || len(report.Actions) != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// +case=A recent empty checkout occupies a full-retention slot. Only owned Depot dependencies in the middle tier are released.
func TestMiddleTierReleasesSelfIgnoredUVBin(t *testing.T) {
	root, create := retentionFixture(t)
	if err := os.Mkdir(filepath.Join(root, "examples"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"pyproject.toml": "[project]\nname='sample'\nversion='0.1.0'\n", "uv.lock": "version = 1\n"} {
		if err := os.WriteFile(filepath.Join(root, "examples", name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, root, "add", "examples")
	fixtureGit(t, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "uv fixture")
	middle := create("middle", false)
	newest := create("newest", false)
	bin := filepath.Join(middle, "examples", ".venv")
	output := filepath.Join(middle, ".private")
	for _, dir := range []string{bin, output} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(bin, ".repokit-dependencies.json"): `{"manager":"uv","fingerprint":"owned"}`,
		filepath.Join(bin, ".gitignore"):                 "*",
		filepath.Join(middle, "notes"):                   "uncommitted",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy := WorktreePolicy{MaxCount: 2, MaxPrepared: 1, Outputs: []string{".private"}}
	for _, dry := range []bool{true, false} {
		report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy, DryRun: dry})
		if err != nil || len(report.Errors) != 0 || len(report.Actions) != 1 || report.Actions[0].Path != middle || report.Actions[0].Action != "release_environment" {
			t.Fatal(report, err)
		}
		if _, err := os.Stat(bin); dry && err != nil || !dry && !os.IsNotExist(err) {
			t.Fatal(dry, err)
		}
	}
	for _, path := range []string{newest, output, filepath.Join(middle, "notes")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorktreeRetentionContract(t *testing.T) {
	var contract struct {
		CheckoutsOldestFirst []string
		Prepared             []string
		Cases                []struct {
			WorktreePolicy
			Remove, Release []string
		}
	}
	data, err := os.ReadFile("../../../conformance/worktree-retention.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	root, create := retentionFixture(t)
	for _, branch := range contract.CheckoutsOldestFirst {
		create(branch, slices.Contains(contract.Prepared, branch))
	}
	for _, c := range contract.Cases {
		report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{DryRun: true, Policy: &c.WorktreePolicy})
		if err != nil || len(report.Errors) != 0 {
			t.Fatal(report, err)
		}
		var removed, released []string
		for _, a := range report.Actions {
			if a.Status != "planned" {
				t.Fatal(a)
			}
			switch a.Action {
			case "remove_worktree":
				removed = append(removed, a.Branch)
			case "release_environment":
				released = append(released, a.Branch)
			default:
				t.Fatal(a)
			}
		}
		if !slices.Equal(removed, c.Remove) || !slices.Equal(released, c.Release) {
			t.Fatal(c, report)
		}
	}
}

// +case=Missing paths take no slot. Reconcile finishes both Git-only and Home-only leftovers and is repeatable.
func TestReconcileMissingWorktrees(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("REPOKIT_HOME", home)
	root, create := retentionFixture(t)
	live := create("live", true)
	lost := create("lost", false)
	orphan := create("orphan", false)
	locked := create("locked", false)
	info, err := Checkout(ctx, lost)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := PersistentDirectory(ctx, root, home)
	if err != nil {
		t.Fatal(err)
	}
	record := func(path string) string {
		return filepath.Join(directory, "clones", Digest(info.CommonDir), "checkouts", Digest(path))
	}
	fixtureGit(t, root, "worktree", "lock", locked)
	fixtureGit(t, lost, "checkout", "--quiet", "--detach", "HEAD")
	for _, path := range []string{lost, locked} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	policy := WorktreePolicy{MaxCount: 2, MaxPrepared: 2}
	clean := func(dry bool, wantCount int) WorktreeCleanReport {
		t.Helper()
		report, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{Policy: &policy, Home: home, DryRun: dry})
		if err != nil || len(report.Errors) > 0 || report.BeforeCount != wantCount || report.RemainingCount != wantCount {
			t.Fatalf("%+v %v", report, err)
		}
		return report
	}
	for _, dry := range []bool{true, false} {
		report := clean(dry, 2)
		status := "completed"
		if dry {
			status = "planned"
		}
		if !slices.ContainsFunc(report.Actions, func(a WorktreeAction) bool {
			return a.Path == lost && a.Status == status && a.Action == "remove_worktree" && a.EstimatedBytes == 0
		}) ||
			!slices.ContainsFunc(report.Actions, func(a WorktreeAction) bool { return a.Path == locked && a.Status == "skipped" && a.Reason == "locked" }) {
			t.Fatal(report.Actions)
		}
		for _, path := range []string{info.GitDir, record(lost)} {
			_, err := os.Lstat(path)
			if (dry && err != nil) || (!dry && !errors.Is(err, os.ErrNotExist)) {
				t.Fatalf("%s: %v (dry=%v)", path, err, dry)
			}
		}
	}
	fixtureGit(t, root, "worktree", "unlock", locked)
	clean(false, 2)
	// Simulate a Git removal that completed before RepoKit published its result.
	fixtureGit(t, root, "worktree", "remove", orphan)
	if _, err := os.Stat(record(orphan)); err != nil {
		t.Fatal(err)
	}
	clean(false, 1)
	if _, err := os.Stat(record(orphan)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(live, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if report := clean(false, 1); len(report.Actions) != 0 {
		t.Fatal(report.Actions)
	}
	fixtureGit(t, root, "rev-parse", "--verify", "lost")
}

// +case=An independent Git removal between ranking and deletion satisfies the policy.
func TestRetentionAcceptsConcurrentRemoval(t *testing.T) {
	root, create := retentionFixture(t)
	create("first", false)
	next := create("next", false)
	onWorktreeAction(t, func(context.Context, slog.Record) {
		if _, err := os.Stat(next); err == nil {
			fixtureGit(t, root, "worktree", "remove", next)
		}
	})
	report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &WorktreePolicy{}})
	if err != nil || len(report.Errors) != 0 || report.RemainingCount != 0 || !slices.ContainsFunc(report.Actions, func(a WorktreeAction) bool {
		return a.Path == next && a.Status == "completed"
	}) {
		t.Fatal(report, err)
	}
}

// +case=Middle-tier reclamation removes ignored Node Bins in their owning gitlink checkout
// without removing the submodule, moving its HEAD or touching unrelated ignored files.
func TestRetentionNodeBinsAcrossGitlink(t *testing.T) {
	root, create := retentionFixture(t)
	source, _ := retentionFixture(t)
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("dist/\n.next/\ntarget/\ncoverage/\nnode_modules/\nprivate/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", source, "engine")
	fixtureGit(t, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qam", "gitlink")
	linked := create("middle", false)
	fixtureGit(t, linked, "-c", "protocol.file.allow=always", "submodule", "update", "--init")
	child := filepath.Join(linked, "engine")
	head := fixtureGit(t, child, "rev-parse", "HEAD")
	bins := []string{filepath.Join(linked, ".next"), filepath.Join(linked, "coverage/lcov-report"), filepath.Join(linked, "dist"), filepath.Join(linked, "node_modules"), filepath.Join(linked, "rust/target"), filepath.Join(child, "dist"), filepath.Join(child, "node_modules")}
	saved := []string{filepath.Join(linked, "private")}
	for _, dir := range append(slices.Clone(bins), saved...) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "item"), []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"rust/Cargo.toml", "rust/target/.rustc_info.json"} {
		if err := os.WriteFile(filepath.Join(linked, path), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy := WorktreePolicy{MaxCount: 1, MaxPrepared: 0}
	for _, dry := range []bool{true, false} {
		report, err := CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &policy, DryRun: dry})
		if err != nil || len(report.Errors) > 0 || len(report.Actions) != 1 || !slices.Equal(report.Actions[0].BinPaths, bins) {
			t.Fatalf("dry=%v: %+v, %v", dry, report, err)
		}
		for _, p := range bins {
			_, err := os.Stat(p)
			if dry && err != nil || !dry && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dry=%v: %s: %v", dry, p, err)
			}
		}
	}
	if fixtureGit(t, child, "rev-parse", "HEAD") != head || fixtureGit(t, linked, "rev-parse", ":engine") != head {
		t.Fatal("gitlink or submodule HEAD changed")
	}
	for _, p := range saved {
		if _, err := os.Stat(filepath.Join(p, "item")); err != nil {
			t.Fatal(err)
		}
	}
}

// +case=An ignored Node output cannot authorize deleting tracked files in a child index.
func TestBinRecoveryProtectsChildIndex(t *testing.T) {
	root, _ := retentionFixture(t)
	child, _ := retentionFixture(t)
	dir := filepath.Join(child, "dist")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, ".gitignore"), []byte("dist/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, child, "add", ".gitignore")
	fixtureGit(t, child, "add", "-f", "dist/source")
	fixtureGit(t, child, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "keep source")
	fixtureGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", child, "engine")
	_, err := CleanBins(context.Background(), root, BinCleanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "engine", "dist", "source")); err != nil {
		t.Fatal(err)
	}
}

// +case=A tagged output cannot authorize removing a bare repository inside it.
func TestTaggedOutputProtectsBareRepository(t *testing.T) {
	root, git := worktreeFixture(t)
	t.Setenv("REPOKIT_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("vendor/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "vendor", "backup.git")
	git("init", "--bare", db)
	if _, err := CleanBins(context.Background(), root, BinCleanOptions{}); err == nil || !strings.Contains(err.Error(), "Git object database") {
		t.Fatal(err)
	}
	fixtureGit(t, db, "rev-parse", "--is-bare-repository")
}

// +case=Physical Bins in an embedded checkout are reclaimable even when its index exceeds the analysis budget.
func TestBinDiscoveryInLargeEmbeddedCheckout(t *testing.T) {
	root, _ := worktreeFixture(t)
	t.Setenv("REPOKIT_HOME", t.TempDir())
	source, _ := retentionFixture(t)
	child := filepath.Join(root, "embedded")
	fixtureGit(t, root, "clone", "-q", source, child)
	blob := strings.TrimSpace(fixtureGit(t, child, "rev-parse", ":package.json"))
	var entries strings.Builder
	for i := 0; i < 10001; i++ {
		fmt.Fprintf(&entries, "100644 %s\tsrc/file%d\n", blob, i)
	}
	cmd := exec.Command("git", "-C", child, "update-index", "--index-info")
	cmd.Stdin = strings.NewReader(entries.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("update-index: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(child, ".gitignore"), []byte("node_modules/\n.next/\nprivate/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node_modules", ".next", "private"} {
		if err := os.Mkdir(filepath.Join(child, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dry := range []bool{true, false} {
		report, err := CleanBins(context.Background(), root, BinCleanOptions{DryRun: dry})
		if err != nil || len(report.Errors) > 0 || len(report.Actions) != 2 {
			t.Fatal(report, err)
		}
		for _, name := range []string{".next", "node_modules"} {
			_, err := os.Stat(filepath.Join(child, name))
			if (dry && err != nil) || (!dry && !errors.Is(err, os.ErrNotExist)) {
				t.Fatalf("dry=%v: %s: %v", dry, name, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(child, "private")); err != nil {
		t.Fatal(err)
	}
}

// +case=An embedded checkout cannot release a Bin containing content tracked only by its enclosing checkout.
func TestBinDiscoveryProtectsEnclosingIndex(t *testing.T) {
	root, git := worktreeFixture(t)
	t.Setenv("REPOKIT_HOME", t.TempDir())
	child := filepath.Join(root, "embedded")
	file := filepath.Join(child, "vendor", "source")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "embedded/vendor/source")
	fixtureGit(t, child, "init", "-q")
	if err := os.WriteFile(filepath.Join(child, ".gitignore"), []byte("vendor/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := CleanBins(context.Background(), root, BinCleanOptions{}); err != nil || len(r.Actions) != 1 || r.Actions[0].Reason != trackedContent {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}

// +case=Both cleanup entrypoints release independently tagged Bins with missing or corrupt receipts and preserve tracked content in a sibling Bin.
func TestTaggedBinsReclaimIndependently(t *testing.T) {
	for _, mode := range []string{"retention", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			root, create := retentionFixture(t)
			checkout := create("middle", false)
			component := filepath.Join(checkout, "without-manifest")
			for _, bin := range []string{"node_modules", "dist", "vendor"} {
				if err := os.MkdirAll(filepath.Join(component, bin), 0700); err != nil {
					t.Fatal(err)
				}
			}
			tracked := filepath.Join(component, "vendor", "source")
			if err := os.WriteFile(tracked, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			fixtureGit(t, checkout, "add", "-f", "without-manifest/vendor/source")
			modules := filepath.Join(component, "node_modules")
			if err := os.WriteFile(filepath.Join(modules, ".repokit-dependencies.json"), []byte("{broken"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, dry := range []bool{true, false} {
				var r WorktreeCleanReport
				var err error
				switch mode {
				case "explicit":
					r, err = CleanBins(context.Background(), checkout, BinCleanOptions{DryRun: dry})
					if err != nil {
						t.Fatal(err)
					}
				case "retention":
					r, err = CleanWorktrees(context.Background(), root, WorktreeCleanOptions{Policy: &WorktreePolicy{MaxCount: 1}, DryRun: dry})
					if err != nil {
						t.Fatal(err)
					}
				}
				if len(r.Errors) != 0 || !slices.ContainsFunc(r.Actions, func(a WorktreeAction) bool { return a.Status == "skipped" && a.Reason == trackedContent }) {
					t.Fatal(r)
				}
				decisions := map[string]string{}
				for _, action := range r.Actions {
					paths := action.BinPaths
					if len(paths) == 0 {
						paths = []string{action.Path}
					}
					for _, path := range paths {
						decisions[path] = action.Status
					}
				}
				want := "completed"
				if dry {
					want = "planned"
				}
				for _, dir := range []string{modules, filepath.Join(component, "dist")} {
					if _, err := os.Stat(dir); decisions[dir] != want || (dry && err != nil) || (!dry && !os.IsNotExist(err)) {
						t.Fatal(dir, err, decisions)
					}
				}
				if _, err := os.Stat(tracked); err != nil || decisions[filepath.Dir(tracked)] != "skipped" {
					t.Fatal(err, decisions)
				}
			}
		})
	}
}

// +case=A replaced Bin named in the release journal survives, while an independent tagged Bin can finish both preview and release.
func TestReplacedBinDoesNotBlockSibling(t *testing.T) {
	root, _ := worktreeFixture(t)
	t.Setenv("REPOKIT_HOME", t.TempDir())
	keep := filepath.Join(root, "node_modules", "vendor")
	drop := filepath.Join(root, "dist")
	for _, dir := range []string{keep, drop} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	info, err := Checkout(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReleaseJournal(filepath.Join(info.GitDir, releaseJournalName), releaseJournal{"node_modules/vendor": {0, 0}}); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		r, err := CleanBins(context.Background(), root, BinCleanOptions{DryRun: dry})
		if err == nil || !strings.Contains(err.Error(), "identity changed") || len(r.Errors) != 2 {
			t.Fatal(r, err)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(drop); dry && err != nil || !dry && !os.IsNotExist(err) {
			t.Fatal(dry, err)
		}
	}
}

// +case=Planning checks locks on registered worktrees without a rev-parse subprocess per checkout.
func TestWorktreePlanningUsesRegisteredPaths(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root, create := retentionFixture(t)
	create("ready", false)
	locked := create("pinned", false)
	fixtureGit(t, root, "worktree", "lock", locked)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	opts := WorktreeCleanOptions{DryRun: true, Policy: &WorktreePolicy{MaxCount: 2, MaxPrepared: 2}}
	report, err := CleanWorktrees(t.Context(), root, opts)
	if err != nil || len(report.Errors) != 0 || report.BeforeCount != 2 || len(report.Actions) != 1 || report.Actions[0].Reason != "locked" || report.Actions[0].Path != locked {
		t.Fatal(report, err)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" {
			continue
		}
		var event struct {
			Event string
			Argv  []string
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Event == "start" && slices.Contains(event.Argv, "rev-parse") {
			t.Errorf("unexpected checkout lookup: %v", event.Argv)
		}
	}
}
