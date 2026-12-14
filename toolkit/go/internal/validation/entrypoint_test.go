package validation_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	repokit "github.com/compforge/repokit/toolkit/go"
)

func validationChild(t *testing.T, root, child, makefile string) {
	t.Helper()
	writeValidationFile(t, root, child+"/pyproject.toml", "[project]\nname='"+strings.ReplaceAll(child, "/", "-")+"'\nversion='0.1.0'\n")
	writeValidationFile(t, root, child+"/code.py", "pass\n")
	if makefile != "" {
		writeValidationFile(t, root, child+"/Makefile", makefile)
	}
}

// +case=Absent local targets skip independently, even when the root provides every target.
// +link=component://docs/validation.md
func TestValidationLocalTargetsOnly(t *testing.T) {
	root := validationRepo(t, "format lint test:\n\t@touch unexpected.out\n")
	validationChild(t, root, "child", "test-local:\n\t@echo child-test > child.out\n")
	writeValidationFile(t, root, "child/uv.lock", "")
	report, err := repokit.Validate(context.Background(), repokit.ValidationRequest{Repository: root, Components: []string{"child"}, Checks: []string{"format", "lint", "test"}, Inputs: map[string]map[string]repokit.CheckInputDeclaration{"child": {"lint": {Witnesses: []string{"absent-receipt"}}}}})
	if err != nil || !report.Passed || !report.InputsConsistent || len(report.Components) != 1 || len(report.Preparation) != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	if report.Preparation[0].Checks[0].Status != "skipped" || report.Components[0].Checks[0].Status != "skipped" || report.Components[0].Checks[1].Status != "passed" {
		t.Fatal(report)
	}
	if len(report.Components[0].Checks[0].DepotWitnesses) != 0 || len(report.Components[0].Checks[0].InputFiles) != 0 {
		t.Fatal("skipped target collected execution evidence")
	}
	if _, err := os.Stat(filepath.Join(root, "unexpected.out")); !os.IsNotExist(err) {
		t.Fatal("root ran", err)
	}
	if _, err := os.Stat(filepath.Join(root, "child/child.out")); err != nil {
		t.Fatal(err)
	}
}

func TestValidationDoesNotReadUnselectedRootMakefile(t *testing.T) {
	root := validationRepo(t, "lint:\n\t@true\n")
	validationChild(t, root, "child", "")
	if err := os.Remove(filepath.Join(root, "Makefile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("child/code.py", filepath.Join(root, "Makefile")); err != nil {
		t.Fatal(err)
	}
	report, err := repokit.Test(context.Background(), repokit.ValidationRequest{Repository: root, Components: []string{"child"}})
	if err != nil || !report.Passed || report.Components[0].Checks[0].Status != "skipped" {
		t.Fatalf("%+v %v", report, err)
	}
	if err := os.Symlink("code.py", filepath.Join(root, "child/Makefile")); err != nil {
		t.Fatal(err)
	}
	if _, err := repokit.PlanValidation(context.Background(), repokit.ValidationRequest{Repository: root, Components: []string{"child"}}); err == nil {
		t.Fatal("local Makefile symlink accepted")
	}
}

func TestValidationUnreadableLocalContractIsNotSkipped(t *testing.T) {
	root := validationRepo(t, "test:\n\t@true\n")
	validationChild(t, root, "child", strings.Repeat("# oversized contract\n", 120000))
	plan, err := repokit.PlanValidation(context.Background(), repokit.ValidationRequest{Repository: root, Components: []string{"child"}, Checks: []string{"test"}})
	if err != nil || len(plan.Components) != 1 || plan.Components[0].Component.Root != "child" || plan.Components[0].Checks[0].Scope != "unavailable" {
		t.Fatalf("%+v %v", plan.Components, err)
	}
}

// +case=Missing targets and unconditional builds do not need a baseline, even when another Component has a focused test target.
// +link=component://docs/validation.md
func TestValidationTargetDemand(t *testing.T) {
	root := validationRepo(t, "lint test:\n\t@echo $(TEST_FILES)\n")
	validationChild(t, root, "sdk", "build:\n\t@echo built\n")
	validationChild(t, root, "service", "lint test:\n\t@false\n")
	validationChild(t, root, "empty", "")
	validationChild(t, root, "broken", "bad !!! :::: = ) $(\n")
	for _, tc := range []struct{ root, check, scope, reason string }{
		{".", "test", "skipped", "non-leaf Component"},
		{"sdk", "build", "full", "full Component check"},
		{"service", "build", "skipped", "Makefile has no build target"},
		{"empty", "build", "skipped", "Component has no Makefile"},
		{"broken", "build", "unavailable", "syntax"},
		{"service", "lint", "skipped", "LINT_FILES"},
		{"service", "test", "skipped", "TEST_FILES"},
	} {
		t.Run(tc.root+"-"+tc.check, func(t *testing.T) {
			for _, automatic := range []bool{true, false} {
				req := repokit.ValidationRequest{Repository: root, Components: []string{tc.root}, Checks: []string{tc.check}, Automatic: automatic}
				if !automatic {
					req.Base = "not-a-revision"
				}
				plan, err := repokit.PlanValidation(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				for _, phase := range plan.Phases {
					if phase.Name == "planning.base" || phase.Name == "planning.diff" || phase.Name == "planning.impact" {
						t.Fatal(plan.Phases)
					}
				}
				check := plan.Components[0].Checks[0]
				if check.Scope != tc.scope || !strings.Contains(check.Reason, tc.reason) || (len(check.Command) > 0) != (tc.scope == "full") {
					t.Fatal(check)
				}
			}
		})
	}
}

// +case=Lint and build share the changed paths, including the previous owner of a deleted file. A focused test adds graph analysis.
func TestValidationDiffAndImpactDemand(t *testing.T) {
	root := validationRepo(t, "build:\n\t@false\n")
	validationChild(t, root, "app", "lint:\n\t@echo $(LINT_FILES)\nbuild:\n\t@true\ntest:\n\t@false\n")
	validationChild(t, root, "child", "build:\n\t@true\n")
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "baseline"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	writeValidationFile(t, root, "app/a.py", "pass\n")
	writeValidationFile(t, root, "app/b.py", "pass\n")
	if err := os.Remove(filepath.Join(root, "child/code.py")); err != nil {
		t.Fatal(err)
	}
	req := repokit.ValidationRequest{Repository: root, Base: "HEAD", Checks: []string{"lint", "test", "build"}, ChangedFiles: []string{"app/a.py", "child/code.py"}}
	run := func(want string) repokit.ValidationPlan {
		t.Helper()
		plan, err := repokit.PlanValidation(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, phase := range plan.Phases {
			if phase.Name == "planning.impact" || phase.Name == "planning.diff" {
				got = append(got, phase.Name)
			}
		}
		if !slices.Equal(got, []string{want}) || (plan.Impact != nil) != (want == "planning.impact") {
			t.Fatal(got, plan.Impact)
		}
		for _, check := range plan.Components[0].Checks {
			if check.Scope != "skipped" || check.Reason != "non-leaf Component" {
				t.Fatal(check)
			}
		}
		if checks := plan.Components[1].Checks; !slices.Equal(checks[0].Files, []string{"a.py"}) || checks[2].Scope != "full" {
			t.Fatal(checks)
		}
		return plan
	}
	plan := run("planning.diff")
	if c := plan.Components[1].Checks[1]; c.Scope != "skipped" || !strings.Contains(c.Reason, "TEST_FILES") {
		t.Fatal(c)
	}
	if c := plan.Components[2].Checks[2]; c.Scope != "full" {
		t.Fatal(c)
	}
	req.ChangedFiles = []string{"app/a.py"}
	plan = run("planning.diff")
	if c := plan.Components[2].Checks[2]; c.Scope != "skipped" {
		t.Fatal(c)
	}
	writeValidationFile(t, root, "app/Makefile", "lint:\n\t@echo $(LINT_FILES)\nbuild:\n\t@true\ntest:\n\t@echo $(TEST_FILES)\n")
	run("planning.impact")
}
