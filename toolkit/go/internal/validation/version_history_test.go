package validation_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	repokit "github.com/compforge/repokit/toolkit/go"
)

// +case:id=version_independent_check_reuse,desc=`Version Documents change between validation rounds`,expect=`Checks reuse without execution; full snapshots change and selected files remain identical`
func TestValidationVersionDocumentsDoNotInvalidateChecks(t *testing.T) {

	root := validationRepo(t, "lint test:\n\t@echo '$(LINT_FILES) $(TEST_FILES)' >> runs.out\n")
	writeValidationFile(t, root, "code.py", "pass\n")
	writeValidationFile(t, root, "VERSION", "1.0.0\n")
	req := repokit.ValidationRequest{HistoryDir: t.TempDir(), Repository: root, Checks: []string{"lint", "test"}, Files: []string{"code.py"}}
	first, err := repokit.Validate(context.Background(), req)
	if err != nil || !first.Passed {
		t.Fatalf("%+v %v", first, err)
	}
	runs, err := os.ReadFile(filepath.Join(root, "runs.out"))
	if err != nil {
		t.Fatal(err)
	}
	previous := first
	for _, change := range []string{"edit", "add", "remove"} {
		switch change {
		case "edit":
			writeValidationFile(t, root, "VERSION", "1.0.1\n")
		case "add":
			writeValidationFile(t, root, "release/VERSION", "2.0.0\n")
		case "remove":
			if err := os.Remove(filepath.Join(root, "VERSION")); err != nil {
				t.Fatal(err)
			}
		}
		next, err := repokit.Validate(context.Background(), req)
		if err != nil || !next.Passed || !next.InputsConsistent || next.Snapshot == previous.Snapshot {
			t.Fatalf("%s: %+v %v", change, next, err)
		}
		for i, check := range next.Components[0].Checks {
			before := previous.Components[0].Checks[i]
			if !check.Reused || check.RunID != before.RunID || check.CheckedAt != before.CheckedAt || check.Scope != "focused" || !reflect.DeepEqual(check.Files, before.Files) {
				t.Fatalf("%s changed check evidence: %+v", change, check)
			}
		}
		actual, err := os.ReadFile(filepath.Join(root, "runs.out"))
		if err != nil || string(actual) != string(runs) {
			t.Fatalf("%s reran checks: %q %v", change, actual, err)
		}
		previous = next
	}
	writeValidationFile(t, root, req.Files[0], "# code changed\n")
	changed, err := repokit.Validate(context.Background(), req)
	if err != nil || !changed.Passed {
		t.Fatalf("%+v %v", changed, err)
	}
	for i, check := range changed.Components[0].Checks {
		if check.Reused || check.RunID == previous.Components[0].Checks[i].RunID {
			t.Fatalf("code edit reused stale evidence: %+v", check)
		}
	}
}

// +case:id=version_snapshot_consistency,desc=`Version changes after planning or during execution`,expect=`Full snapshot guards invalidate the round despite history reuse exclusions`
func TestValidationVersionChangesStillInvalidateFrozenRounds(t *testing.T) {
	root := validationRepo(t, "test:\n\t@echo run >> runs.out\n")
	writeValidationFile(t, root, "VERSION", "1\n")
	plan := validationPlan(t, root, "test")
	writeValidationFile(t, root, "VERSION", "2\n")
	report, err := repokit.ExecuteValidation(context.Background(), plan)
	if err != nil || report.InputsConsistent || report.Passed || len(report.Components) != 0 {
		t.Fatalf("stale snapshot accepted: %+v %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(root, "runs.out")); !os.IsNotExist(err) {
		t.Fatal("stale plan executed", err)
	}
	writeValidationFile(t, root, "Makefile", "test:\n\t@echo 3 > VERSION\n")
	report, err = repokit.Validate(context.Background(), repokit.ValidationRequest{Repository: root, Checks: []string{"test"}})
	if err != nil || report.InputsConsistent || report.Passed || report.Components[0].Checks[0].Status != "passed" {
		t.Fatalf("concurrent version change accepted: %+v %v", report, err)
	}
}

// +case=An explicit version dependency invalidates the test while the default lint action can reuse.
func TestExplicitVersionInputs(t *testing.T) {
	for _, d := range []repokit.CheckInputDeclaration{{Paths: []string{"VERSION"}}, {Paths: []string{"."}}, {Components: []string{"."}}} {
		root := validationRepo(t, "lint:\n\t@true\ntest:\n\t@test $$(cat VERSION) = 1\n")
		writeValidationFile(t, root, "VERSION", "1\n")
		req := repokit.ValidationRequest{Repository: root, HistoryDir: t.TempDir(), Checks: []string{"lint", "test"}, Inputs: map[string]map[string]repokit.CheckInputDeclaration{".": {"test": d}}}
		first, err := repokit.Validate(t.Context(), req)
		if err != nil || !first.Passed {
			t.Fatal(first, err)
		}
		writeValidationFile(t, root, "VERSION", "2\n")
		next, err := repokit.Validate(t.Context(), req)
		if err != nil || next.Passed || !next.Components[0].Checks[0].Reused || next.Components[0].Checks[1].Status != "failed" {
			t.Fatal(next, err)
		}
	}
}
