package depot_test

import (
	"context"
	"encoding/json"
	"github.com/compforge/repokit/toolkit/go/depot"
	"github.com/compforge/repokit/toolkit/go/state"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root, name, text string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T, script string) string {
	t.Helper()
	root := t.TempDir()
	cmd := exec.Command("git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	write(t, root, ".gitignore", "node_modules/\n.venv/\ncalls\nstarted\n")
	write(t, root, "package.json", `{"name":"fixture","packageManager":"npm@10.0.0","workspaces":["apps/*"]}`)
	write(t, root, "package-lock.json", `{"lockfileVersion":3}`)
	write(t, root, "apps/a/package.json", `{"name":"a"}`)
	write(t, root, "apps/b/package.json", `{"name":"b"}`)
	bin := t.TempDir()
	write(t, bin, "npm", "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(filepath.Join(bin, "npm"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REPOKIT_HOME", t.TempDir())
	return root
}

const install = "echo install >> calls\nmkdir -p node_modules\necho installed"

// +case=Shared workspace Bins install once and reuse receipts; lock or member manifest changes invalidate readiness.
func TestSharedInstallationAndReuse(t *testing.T) {
	root := fixture(t, install)
	before, err := depot.Inspect(context.Background(), root, depot.Options{Components: []string{"apps/a"}})
	if err != nil || !before.Complete || len(before.Bins) != 1 || len(before.Bins[0].Components) != 3 || before.Bins[0].Status != "missing" {
		t.Fatal(before, err)
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules")); !os.IsNotExist(err) {
		t.Fatal("inspection wrote output", err)
	}
	report, err := depot.Prepare(context.Background(), root, depot.Options{})
	if err != nil || len(report.Bins) != 1 || report.Bins[0].Status != "ready" || !report.Bins[0].Executed {
		t.Fatal(report, err)
	}
	report, err = depot.Prepare(context.Background(), root, depot.Options{})
	if err != nil || report.Bins[0].Action != "reused" || report.Bins[0].Executed {
		t.Fatal(report, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "calls"))
	if string(data) != "install\n" {
		t.Fatal(string(data))
	}
	write(t, root, "apps/b/package.json", `{"name":"b","version":"2.0.0"}`)
	report, err = depot.Inspect(context.Background(), root, depot.Options{})
	if err != nil || report.Bins[0].Status != "stale" {
		t.Fatal(report, err)
	}
}
func TestPresentAndUnsupported(t *testing.T) {
	root := fixture(t, install)
	if err := os.Mkdir(filepath.Join(root, "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	report, err := depot.Prepare(context.Background(), root, depot.Options{})
	if err != nil || report.Bins[0].Status != "present" || report.Bins[0].Action != "preserved" || report.Bins[0].Executed {
		t.Fatal(report, err)
	}
	if err := os.Remove(filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "package-lock.json")); err != nil {
		t.Fatal(err)
	}
	report, err = depot.Prepare(context.Background(), root, depot.Options{})
	if err == nil || report.Bins[0].Action != "unsupported" || report.Bins[0].Executed {
		t.Fatal(report, err)
	}
	if _, err = depot.Inspect(context.Background(), root, depot.Options{Components: []string{"unknown"}}); err == nil {
		t.Fatal("unknown component accepted")
	}
}

// +case=Installer failure, changing inputs and cancellation never produce a ready receipt.
func TestFailedInstallation(t *testing.T) {
	for _, tc := range []struct {
		name, script, action string
		timeout              time.Duration
	}{
		{"exit", "mkdir -p node_modules; echo broken >&2; exit 3", "failed", 0},
		{"input changed", install + "\necho changed >> package-lock.json", "failed", 0},
		{"missing output", "true", "failed", 0},
		{"cancel", "mkdir -p node_modules; touch started; sleep 30", "uncertain", 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t, tc.script)
			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
				// Cancel after installation starts, independent of Git inspection latency.
				go func() {
					ticker := time.NewTicker(10 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
								cancel()
								return
							}
						}
					}
				}()
			}
			report, err := depot.Prepare(ctx, root, depot.Options{})
			if err == nil || len(report.Bins) != 1 || report.Bins[0].Action != tc.action || report.Bins[0].Status == "ready" {
				t.Fatal(report, err)
			}
			if _, e := os.Stat(filepath.Join(root, "node_modules/.repokit-dependencies.json")); !os.IsNotExist(e) {
				t.Fatal("ready receipt survived", e)
			}
		})
	}
}
func TestUnsafeAndTrackedBins(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := fixture(t, install)
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "node_modules")); err != nil {
			t.Fatal(err)
		}
		r, err := depot.Prepare(context.Background(), root, depot.Options{})
		if err == nil || r.Bins[0].Executed || r.Bins[0].Status != "unsupported" {
			t.Fatal(r, err)
		}
	})
	t.Run("tracked", func(t *testing.T) {
		root := fixture(t, install)
		write(t, root, "node_modules/file", "valuable")
		write(t, root, "node_modules/.repokit-dependencies.json", `{"fingerprint":"stale","manager":"npm"}`)
		cmd := exec.Command("git", "-C", root, "add", "-f", "node_modules/file")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
		r, err := depot.Prepare(context.Background(), root, depot.Options{})
		if err == nil || r.Bins[0].Executed {
			t.Fatal(r, err)
		}
		data, _ := os.ReadFile(filepath.Join(root, "node_modules/file"))
		if string(data) != "valuable" {
			t.Fatal(string(data))
		}
	})
}

// +case=Preparation waits for the shared cleanup lease, honors the caller deadline, then executes only once across concurrent callers.
func TestLeaseAndConcurrentPreparation(t *testing.T) {
	root := fixture(t, install)
	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- state.WithCheckoutResources(context.Background(), root, []string{"node_modules"}, func(context.Context) error { close(locked); <-release; return nil })
	}()
	<-locked
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	r, err := depot.Prepare(ctx, root, depot.Options{})
	if err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatal(r, err)
	}
	// The caller's deadline may expire during initial inspection, before Bins exist.
	for _, bin := range r.Bins {
		if bin.Executed {
			t.Fatal("installation ran while the lease was held", r)
		}
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, e := depot.Prepare(context.Background(), root, depot.Options{}); results <- e }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(root, "calls"))
	if strings.Count(string(data), "install") != 1 {
		t.Fatal(string(data))
	}
}
func TestUVEnvironmentAndReceipt(t *testing.T) {
	root := fixture(t, install)
	os.Remove(filepath.Join(root, "package.json"))
	os.RemoveAll(filepath.Join(root, "apps"))
	write(t, root, "pyproject.toml", "[project]\nname='fixture'\nversion='1.0.0'\n")
	write(t, root, "uv.lock", "version = 1\n")
	bin := strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0]
	write(t, bin, "uv", "#!/bin/sh\ntest -z \"$VIRTUAL_ENV$UV_PROJECT_ENVIRONMENT\" || exit 7\nmkdir -p .venv\n")
	os.Chmod(filepath.Join(bin, "uv"), 0755)
	t.Setenv("VIRTUAL_ENV", "elsewhere")
	t.Setenv("UV_PROJECT_ENVIRONMENT", "elsewhere")
	r, err := depot.Prepare(context.Background(), root, depot.Options{})
	if err != nil || r.Bins[0].Status != "ready" {
		t.Fatal(r, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".venv/.repokit-dependencies.json"))
	var receipt map[string]string
	if json.Unmarshal(data, &receipt) != nil || receipt["manager"] != "uv" || receipt["generation"] == "" {
		t.Fatal(string(data))
	}
}

// +case=Members share their installation root's depot recipe; selecting one member leaves unrelated Components untouched.
func TestSharedComponentDepot(t *testing.T) {
	root := fixture(t, "echo default >> calls; exit 7")
	write(t, root, "other/package.json", `{"dependencies":{"library":"1"}}`)
	write(t, root, "Makefile", ".PHONY: depot\ndepot:\n\t@echo project >> calls\n\t@mkdir -p node_modules\n")
	ctx := context.Background()
	selected := depot.Options{Components: []string{"apps/a", "apps/b"}}
	plan, err := depot.Inspect(ctx, root, selected)
	if err != nil || len(plan.Recipes) != 1 || plan.Recipes[0].Executed || len(plan.Bins) != 1 {
		t.Fatal(plan, err)
	}
	report, err := depot.Prepare(ctx, root, selected)
	if err != nil || len(report.Recipes) != 1 || !report.Recipes[0].Executed || len(report.Bins) != 1 || report.Bins[0].Status != "ready" {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(filepath.Join(root, "other/node_modules")); !os.IsNotExist(err) {
		t.Fatal("prepared unselected Component", err)
	}
	verified, err := depot.Inspect(ctx, root, selected)
	if err != nil || verified.Bins[0].Status != "ready" || verified.Bins[0].RecipeRoot != "." {
		t.Fatal(verified, err)
	}
	write(t, root, "Makefile", "depot:\n\t@echo project-error >&2; exit 2\n")
	report, err = depot.Prepare(ctx, root, selected)
	if err == nil || report.Complete || report.Recipes[0].ExitCode == nil || !strings.Contains(report.Recipes[0].Stderr, "project-error") {
		t.Fatal(report, err)
	}
	if report.Bins[0].Action != "failed" || report.Bins[0].Status == "ready" {
		t.Fatal(report.Bins[0])
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules/.repokit-dependencies.json")); !os.IsNotExist(err) {
		t.Fatal("old receipt survived failure", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "calls")); err != nil || string(data) != "project\n" {
		t.Fatal(string(data), err)
	}
}

// +case=Independent Components select their own commands, mixing custom targets and native defaults in one round.
func TestMonorepoComponentDepot(t *testing.T) {
	root := fixture(t, install)
	write(t, root, "web/package.json", `{"dependencies":{"pkg":"1"}}`)
	write(t, root, "web/Makefile", "depot:\n\t@mkdir -p node_modules; echo web > calls\n")
	write(t, root, "server/package.json", `{"packageManager":"npm@10"}`)
	write(t, root, "server/package-lock.json", "{}")
	opts := depot.Options{Components: []string{"web", "server"}}
	report, err := depot.Prepare(context.Background(), root, opts)
	if err != nil || len(report.Recipes) != 1 || report.Recipes[0].Root != "web" || len(report.Bins) != 2 {
		t.Fatal(report, err)
	}
	for _, bin := range report.Bins {
		if bin.Status != "ready" {
			t.Fatal(bin)
		}
	}
	for component, want := range map[string]string{"web": "web\n", "server": "install\n"} {
		got, err := os.ReadFile(filepath.Join(root, component, "calls"))
		if err != nil || string(got) != want {
			t.Fatal(component, string(got), err)
		}
	}
	write(t, root, "server/Makefile", "depot:\n\t@mkdir -p node_modules; echo server > calls\n")
	report, err = depot.Prepare(context.Background(), root, opts)
	if err != nil || len(report.Recipes) != 2 {
		t.Fatal(report, err)
	}
	for _, recipe := range report.Recipes {
		if !recipe.Executed {
			t.Fatal(recipe)
		}
	}
}

// +case=If a multi-Bin target cannot start, earlier Bins retain the exact receipt from their last successful preparation.
func TestComponentDepotPreservesReceiptBeforeStart(t *testing.T) {
	for _, failure := range []string{"symlink", "tracked", "readonly_directory", "missing_make"} {
		t.Run(failure, func(t *testing.T) {
			root := fixture(t, install)
			write(t, root, "pyproject.toml", "[project]\nname='fixture'\nversion='0.1.0'\n")
			write(t, root, "uv.lock", "version = 1\n")
			write(t, root, "Makefile", "depot:\n\t@mkdir -p .venv node_modules\n\t@echo run >> calls\n")
			ctx := context.Background()
			options := depot.Options{Components: []string{"."}}
			if _, err := depot.Prepare(ctx, root, options); err != nil {
				t.Fatal(err)
			}
			receiptPath := filepath.Join(root, ".venv", ".repokit-dependencies.json")
			before, err := os.ReadFile(receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			expected := "depot.install_failed"
			switch failure {
			case "symlink":
				modules := filepath.Join(root, "node_modules")
				target := filepath.Join(t.TempDir(), "modules")
				if err := os.Rename(modules, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, modules); err != nil {
					t.Fatal(err)
				}
				expected = "depot.unsupported"
			case "tracked":
				write(t, root, "node_modules/owned", "tracked")
				cmd := exec.Command("git", "-C", root, "add", "-f", "node_modules/owned")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(string(out), err)
				}
				expected = "depot.tracked_resource"
			case "readonly_directory":
				modules := filepath.Join(root, "node_modules")
				if err := os.Chmod(modules, 0555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(modules, 0755) })
				probe, err := os.CreateTemp(modules, "probe")
				if err == nil {
					probe.Close()
					t.Skip("filesystem permits writes to a read-only directory")
				}
				expected = "depot.receipt_failed"
			case "missing_make":
				git, err := exec.LookPath("git")
				if err != nil {
					t.Fatal(err)
				}
				bin := t.TempDir()
				if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin)
			}
			report, err := depot.Prepare(ctx, root, options)
			if err == nil || len(report.Recipes) != 1 || report.Recipes[0].Executed || report.Recipes[0].Error == nil || report.Recipes[0].Error.Code != expected {
				t.Fatal(report, err)
			}
			after, err := os.ReadFile(receiptPath)
			if err != nil || string(after) != string(before) {
				t.Fatalf("receipt changed before make started: %v", err)
			}
			report, err = depot.Inspect(ctx, root, options)
			if err != nil || len(report.Bins) != 2 || report.Bins[0].Path != ".venv" || report.Bins[0].Status != "ready" {
				t.Fatal(report, err)
			}
		})
	}
}

// +case=Preparing a component inside another Make invocation executes its recipe even when the parent requests a dry run.
func TestComponentDepotWithoutBins(t *testing.T) {
	t.Setenv("MAKELEVEL", "2")
	t.Setenv("MAKEFLAGS", "nw")
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	write(t, root, "server/Makefile", "depot:\n\t@echo native-toolchain\n")
	report, err := depot.Prepare(context.Background(), root, depot.Options{})
	if err != nil || len(report.Bins) != 0 || len(report.Recipes) != 1 || report.Recipes[0].Stdout != "native-toolchain\n" {
		t.Fatal(report, err)
	}
}

// +case=First inspection merges tagged directories with shared and absent declarations, independently of history.
func TestInspectExistingCheckoutBins(t *testing.T) {
	root := fixture(t, install)
	write(t, root, "apps/a/.venv/lib/installed", "")
	write(t, root, "apps/a/dist/node_modules/nested", "")
	write(t, root, "apps/b/vendor/package", "")
	write(t, root, "backend/pyproject.toml", "[project]")
	write(t, root, "backend/uv.lock", "")
	write(t, root, "node_modules/already-installed", "")
	nested := filepath.Join(root, "nested")
	if out, err := exec.Command("git", "init", "-q", nested).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	write(t, nested, "dist/file", "")
	inspect := func(components ...string) []depot.Bin {
		t.Helper()
		r, err := depot.Inspect(context.Background(), root, depot.Options{Components: components})
		if err != nil || !r.Complete {
			t.Fatalf("%+v %v", r, err)
		}
		return r.Bins
	}
	all := inspect()
	if len(all) != 5 || all[2].Path != "apps/b/vendor" || all[3].Path != "backend/.venv" || all[3].Status != "missing" {
		t.Fatal(all)
	}
	selected := inspect("apps/a")
	if len(selected) != 3 || selected[0].Path != "apps/a/.venv" || selected[0].Kind != "dependencies" ||
		selected[1].Path != "apps/a/dist" || selected[1].Kind != "output" ||
		selected[2].Path != "node_modules" || selected[2].Status != "present" || len(selected[2].Components) != 3 {
		t.Fatal(selected)
	}
	for _, bin := range selected[:2] {
		if bin.Status != "observed" || len(bin.Components) != 1 || bin.Components[0] != "apps/a" {
			t.Fatal(bin)
		}
	}
	prepared, err := depot.Prepare(context.Background(), root, depot.Options{Components: []string{"apps/a"}})
	if err != nil || len(prepared.Bins) != 1 || prepared.Bins[0].Action != "preserved" {
		t.Fatal(prepared, err)
	}
}
