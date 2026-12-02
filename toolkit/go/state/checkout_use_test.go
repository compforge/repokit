//go:build darwin || linux

package state

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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
	clean(0, false)
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("checkout remains: %v", err)
	}
}
