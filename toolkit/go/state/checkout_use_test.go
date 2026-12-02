//go:build darwin || linux

package state

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/git"
)

// +case=A live user in a nested checkout protects its enclosing worktree and Bins. A sibling is reclaimed in the same sweep. Process exit releases protection.
func TestReclaimWhileCheckoutInUse(t *testing.T) {
	if path := os.Getenv("REPOKIT_TEST_ACTIVE_CHECKOUT"); path != "" {
		release, err := AcquireCheckoutUse(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	root, create := retentionFixture(t)
	active := create("active", true)
	idle := create("idle", false)
	child := filepath.Join(active, "child")
	fixtureGit(t, active, "init", "-q", child)

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReclaimWhileCheckoutInUse$")
	cmd.Env = append(os.Environ(), "REPOKIT_TEST_ACTIVE_CHECKOUT="+child)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("checkout user startup: %q %v", line, err)
	}

	alias := filepath.Join(root, "alias")
	if err := os.Symlink(active, alias); err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(root, active)
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{active, relative, filepath.Base(active), alias} {
		for _, force := range []bool{false, true} {
			result := RemoveWorktree(ctx, root, selector, RemoveWorktreeOptions{Force: force})
			var busy *errs.Error
			if !errors.As(result.Err, &busy) || busy.Code != "state.checkout_in_use" || busy.Subject != active || result.Uncertain || result.ExitCode == 0 {
				t.Fatalf("remove %q force=%v: %+v", selector, force, result)
			}
		}
	}

	clean := func(count int, dry bool) WorktreeCleanReport {
		t.Helper()
		r, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{DryRun: dry, Policy: &WorktreePolicy{MaxCount: count}})
		if err != nil || len(r.Errors) > 0 {
			t.Fatal(r, err)
		}
		return r
	}
	requireBusy := func(r WorktreeCleanReport, action string) {
		t.Helper()
		for _, a := range r.Actions {
			if a.Path == active && a.Action == action && a.Status == "skipped" && a.Reason == "checkout_in_use" {
				return
			}
		}
		t.Fatalf("missing busy checkout for %s: %+v", action, r)
	}
	for _, dry := range []bool{true, false} {
		explicit, err := CleanBins(ctx, active, BinCleanOptions{DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		requireBusy(explicit, "release_environment")
		requireBusy(clean(2, dry), "release_environment")
		requireBusy(clean(0, dry), "remove_worktree")
	}
	if _, err := os.Stat(idle); !os.IsNotExist(err) {
		t.Fatalf("idle sibling remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(active, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected terminated holder")
	}
	clean(1, false)
	if _, err := os.Stat(filepath.Join(active, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("Bin remains: %v", err)
	}
	if plan := clean(0, true); len(plan.Actions) != 1 || plan.Actions[0].Status != "planned" || plan.Actions[0].Path != active {
		t.Fatal(plan)
	}
	// Git still protects the dirty checkout after the use lease is released.
	if result := RemoveWorktree(ctx, root, active, RemoveWorktreeOptions{}); result.Err == nil {
		t.Fatal("removed dirty checkout without force")
	}
	if result := RemoveWorktree(ctx, root, filepath.Base(active), RemoveWorktreeOptions{Force: true}); result.Err != nil {
		t.Fatal(result.Err)
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("checkout remains: %v", err)
	}
}

// +case=An ambiguous Git suffix cannot remove a sibling; a missing worktree can retire just its registration.
func TestRemoveWorktreeSelectsRegisteredTarget(t *testing.T) {
	root, git := worktreeFixture(t)
	ctx := context.Background()
	for _, parent := range []string{"a", "b"} {
		target := filepath.Join(root, parent, "same")
		git("worktree", "add", "-q", "--detach", target)
	}
	if result := RemoveWorktree(ctx, root, "same", RemoveWorktreeOptions{Force: true}); result.Err == nil {
		t.Fatal("ambiguous worktree removed")
	}
	first := filepath.Join(root, "a", "same")
	second := filepath.Join(root, "b", "same")
	if err := os.Rename(first, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if result := RemoveWorktree(ctx, root, "./a/same", RemoveWorktreeOptions{}); result.Err != nil {
		t.Fatal(result.Err)
	}
	entries, err := ListWorktrees(ctx, root)
	if err != nil || len(entries) != 2 || entries[1].Path != second {
		t.Fatal(entries, err)
	}
}

// +case=A Depot callback protects its checkout and excludes legacy writers while a sibling can prepare, be created and be reclaimed.
func TestDepotPreparationAllowsSiblingMaintenance(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root, create := retentionFixture(t)
	active := create("active", true)
	sibling := filepath.Join(t.TempDir(), "sibling")
	info, err := Checkout(ctx, active)
	if err != nil {
		t.Fatal(err)
	}
	compat := filepath.Join(info.CommonDir, worktreeLock)
	err = WithCheckoutResources(ctx, active, nil, func(ctx context.Context) error {
		if unlock, err := git.TryAcquireLease(ctx, compat); err == nil {
			unlock()
			t.Fatal("legacy writer entered during preparation")
		}
		ensure, err := EnsureWorktree(ctx, root, sibling, EnsureWorktreeOptions{Branch: "sibling", Base: "HEAD"})
		if err != nil || !ensure.Confirmed {
			t.Fatal(ensure, err)
		}
		sibling = ensure.Checkout
		if err := WithCheckoutResources(ctx, sibling, nil, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		for _, dry := range []bool{true, false} {
			clean, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{Policy: &WorktreePolicy{}, SkipBusy: true, DryRun: dry})
			if err != nil || len(clean.Errors) != 0 {
				t.Fatal(clean, err)
			}
			got := map[string]string{}
			for _, a := range clean.Actions {
				got[a.Path] = a.Status + "/" + a.Reason
			}
			want := "completed/max_count"
			if dry {
				want = "planned/max_count"
			}
			if got[active] != "skipped/checkout_in_use" || got[sibling] != want {
				t.Fatal(got)
			}
		}
		if _, err := os.Stat(sibling); !os.IsNotExist(err) {
			t.Fatal("sibling was not reclaimed", err)
		}
		if _, err := os.Stat(filepath.Join(active, "node_modules")); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A legacy writer gets its exclusive lease back after callback exit.
	unlock, err := git.TryAcquireLease(ctx, compat)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	wait, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	err = WithCheckoutResources(wait, active, nil, func(context.Context) error {
		t.Fatal("preparation entered during legacy write")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// +case=Concurrent writers get one durable claim. A foreign release cannot authorize cleanup.
func TestCheckoutWriterClaimAndReclamation(t *testing.T) {
	ctx := context.Background()
	root, create := retentionFixture(t)
	linked := create("claimed", false)
	out := make(chan WriterResult, 2)
	for _, id := range []string{"first", "second"} {
		go func() {
			result, err := CheckoutWriterState(ctx, linked, "claim", id, os.Getpid(), time.Minute)
			if err != nil {
				t.Error(err)
			}
			out <- result
		}()
	}
	a, b := <-out, <-out
	if a.Action == "busy" {
		a, b = b, a
	}
	if a.Action != "claimed" || b.Action != "busy" || b.Writer.Owner != a.Writer.Owner {
		t.Fatal(a, b)
	}
	for _, op := range []string{"claim", "release"} {
		result, err := CheckoutWriterState(ctx, linked, op, "guest", 0, time.Minute)
		if err != nil || result.Action != "busy" {
			t.Fatal(result, err)
		}
	}
	if _, err := CheckoutWriterState(ctx, root, "claim", "primary", 0, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		clean, err := CleanWorktrees(ctx, root, WorktreeCleanOptions{Policy: &WorktreePolicy{}, DryRun: dry})
		if err != nil || len(clean.Actions) != 1 || clean.Actions[0].Reason != checkoutInUse {
			t.Fatal(clean, err)
		}
		bins, err := CleanBins(ctx, linked, BinCleanOptions{DryRun: dry})
		if err != nil || len(bins.Actions) != 1 || bins.Actions[0].Reason != checkoutInUse {
			t.Fatal(bins, err)
		}
	}
	if r := RemoveWorktree(ctx, root, linked, RemoveWorktreeOptions{Force: true}); r.Err == nil {
		t.Fatal("removed active checkout")
	}
	if r, err := CheckoutWriterState(ctx, linked, "release", a.Writer.Owner, 0, 0); err != nil || r.Action != "released" {
		t.Fatal(r, err)
	}
	if r := RemoveWorktree(ctx, root, linked, RemoveWorktreeOptions{}); r.Err != nil {
		t.Fatal(r.Err)
	}
}

func TestExpiredCheckoutWriterCanBeReplaced(t *testing.T) {
	ctx := context.Background()
	root, _ := retentionFixture(t)
	for _, test := range []struct {
		pid    int
		action string
	}{{os.Getpid(), "held"}, {0, "free"}} {
		if _, err := CheckoutWriterState(ctx, root, "claim", "previous", test.pid, time.Nanosecond); err != nil {
			t.Fatal(err)
		}
		state, err := CheckoutWriterState(ctx, root, "status", "", 0, 0)
		if err != nil || state.Action != test.action {
			t.Fatal(state, err)
		}
	}
	state, err := CheckoutWriterState(ctx, root, "claim", "new", 0, time.Minute)
	if err != nil || state.Action != "claimed" || state.Writer.Owner != "new" {
		t.Fatal(state, err)
	}
}
