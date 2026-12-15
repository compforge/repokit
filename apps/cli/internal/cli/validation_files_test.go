package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go"
)

// +case=Explicit CLI files select their owner through format and validation; a conflicting Component boundary fails before checks run.
// +link=component://docs/validation.md
func TestValidationCLIFileOwners(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "selected.py", "# selected\n")
	put(t, root, "Makefile", "format lint test:\n\t@echo $(LINT_FILES) $(TEST_FILES)\n")
	put(t, root, "child/pyproject.toml", "[project]\nname='child'\nversion='0.1.0'\n")
	put(t, root, "child/Makefile", "format lint test:\n\t@false\n")
	args := []string{"validate", "--repo", root, "--home", home, "--file", "selected.py", "--check", "format,lint,test", "--json"}
	var out, stderr bytes.Buffer
	if code := Execute(context.Background(), args, nil, &out, &stderr); code != 0 {
		t.Fatalf("exit=%d %s %s", code, &out, &stderr)
	}
	var report repokit.ValidationReport
	if err := json.Unmarshal(resultData(t, out.Bytes()), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Passed || !report.InputsConsistent || len(report.Components) != 1 || report.Components[0].Component.Root != "." || len(report.Preparation) != 1 || report.Preparation[0].Component.Root != "." {
		t.Fatalf("unexpected file selection: %s", &out)
	}
	out.Reset()
	stderr.Reset()
	if code := Execute(context.Background(), append(args, "--component", "child"), nil, &out, &stderr); code == 0 || !strings.Contains(out.String(), "outside selected Components") {
		t.Fatalf("conflicting boundary accepted: exit=%d %s %s", code, &out, &stderr)
	}
}

// +case=Automatic scope includes branch and worktree changes, keeps check-specific Makefile contracts and reports an unavailable baseline.
func TestValidationCLIAutomaticScope(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "Makefile", "lint:\n\t@true\ntest:\n\t@echo $(TEST_FILES)\n")
	gitCommand(t, root, "add", "Makefile")
	gitCommand(t, root, "commit", "-qm", "test recipe")
	checks := func(extra ...string) []repokit.CheckSpec {
		t.Helper()
		var out, stderr bytes.Buffer
		args := append([]string{"validate", "--repo", root, "--component", ".", "--home", home, "--plan", "--json"}, extra...)
		if code := Execute(t.Context(), args, nil, &out, &stderr); code != 0 {
			t.Fatalf("exit %d: %s %s", code, &out, &stderr)
		}
		var plan repokit.ValidationPlan
		if err := json.Unmarshal(resultData(t, out.Bytes()), &plan); err != nil {
			t.Fatal(err)
		}
		return plan.Components[0].Checks
	}
	got := checks()
	if got[1].Decision != "unavailable" || !strings.Contains(got[1].Reason, "baseline unavailable") {
		t.Fatalf("unknown baseline: %+v", got[1])
	}
	gitCommand(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitCommand(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	gitCommand(t, root, "switch", "-qc", "topic")
	put(t, root, "README.md", "documentation only\n")
	got = checks()
	if got[0].Decision != "skipped" || got[1].Decision != "skipped" {
		t.Fatalf("documentation: %+v", got)
	}
	put(t, root, "first_test.go", "package main\nimport \"testing\"\nfunc TestFirst(t *testing.T){}\n")
	gitCommand(t, root, "add", "first_test.go")
	gitCommand(t, root, "commit", "-qm", "first test")
	put(t, root, "next_test.go", "package main\nimport \"testing\"\nfunc TestNext(t *testing.T){}\n")
	got = checks()
	if got[0].Decision != "skipped" || !strings.Contains(got[0].Reason, "LINT_FILES") || got[1].Scope != "focused" || !slices.Equal(got[1].Files, []string{"first_test.go", "next_test.go"}) {
		t.Fatalf("branch plus working tree: %+v", got)
	}
	if got := checks("--full"); got[0].Scope != "full" || got[1].Scope != "full" || len(got[1].Files) != 0 {
		t.Fatalf("explicit full: %+v", got)
	}
	put(t, root, "Makefile", "lint:\n\t@true\ntest:\n\t@echo running $(TEST_FILES)\n")
	if got := checks(); got[1].Scope != "focused" || !slices.Equal(got[1].Files, []string{"first_test.go", "next_test.go"}) {
		t.Fatalf("configuration change: %+v", got)
	}
	put(t, root, "Makefile", "lint:\n\t@true\ntest:\n\t@false\n")
	got = checks()
	for i, variable := range []string{"LINT_FILES", "TEST_FILES"} {
		if got[i].Decision != "skipped" || len(got[i].Command) != 0 || !strings.Contains(got[i].Reason, variable) || !strings.Contains(got[i].Reason, "--full") {
			t.Fatalf("missing %s: %+v", variable, got[i])
		}
	}
	if got := checks("--full"); got[0].Scope != "full" || got[1].Scope != "full" {
		t.Fatalf("full checks without selectors: %+v", got)
	}
}

// +case=A project can select a test through a literal Make prerequisite even without a graph route.
func TestValidationDeclaredTestDependency(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "model.py", "value = 1\n")
	put(t, root, "tests/test_api.py", "assert True\n")
	put(t, root, "tests/test_other.py", "assert True\n")
	put(t, root, "Makefile", "lint:\n\t@echo $(LINT_FILES)\ntest:\n\t@echo $(TEST_FILES)\ntests/test_api.py: model.py\ntests/test_other.py: | model.py\n")
	gitCommand(t, root, "add", ".")
	gitCommand(t, root, "commit", "-qm", "declare source dependency")
	put(t, root, "model.py", "value = 2\n")
	var out, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"validate", "--repo", root, "--home", home, "--base", "HEAD", "--plan", "--json"}, nil, &out, &stderr); code != 0 {
		t.Fatalf("%d: %s %s", code, &out, &stderr)
	}
	var plan repokit.ValidationPlan
	if err := json.Unmarshal(resultData(t, out.Bytes()), &plan); err != nil {
		t.Fatal(err)
	}
	checks := plan.Components[0].Checks
	if !slices.Equal(checks[0].Files, []string{"model.py"}) || !slices.Equal(checks[1].Files, []string{"tests/test_api.py"}) || len(plan.Impact.TestSelection.Reasons) != 1 || plan.Impact.TestSelection.Reasons[0].Kind != "make_prerequisite" {
		t.Fatalf("checks: %+v selection: %+v", checks, plan.Impact.TestSelection)
	}
}

func TestValidationCLISkippedTargets(t *testing.T) {
	root := fixture(t)
	put(t, root, "Makefile", "lint test:\n\t@false\n")
	var out, stderr bytes.Buffer
	code := Execute(t.Context(), []string{"validate", "--repo", root, "--home", t.TempDir(), "--component", "."}, nil, &out, &stderr)
	if code != 0 || strings.Contains(out.String(), "planning.impact") || strings.Contains(out.String(), "execute=") {
		t.Fatalf("exit %d: %s %s", code, &out, &stderr)
	}
	for _, want := range []string{
		". lint: skipped — Makefile does not reference LINT_FILES",
		". test: skipped — Makefile does not reference TEST_FILES",
		". build: skipped — Makefile has no build target",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
}
