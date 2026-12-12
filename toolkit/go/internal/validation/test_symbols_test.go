package validation_test

import (
	"os/exec"
	"strings"
	"testing"

	repokit "github.com/compforge/repokit/toolkit/go"
)

// +case=Only incremental tests on an opted-in target receive changed and directly matched functions. Full checks ignore inherited selections.
// +link=repo://docs/validation.md#测试选择与耗时
func TestValidationTestSymbols(t *testing.T) {
	root := validationRepo(t, "test:\n\t@echo '$(TEST_FILES)|$(TEST_SYMBOLS)'\n")
	writeValidationFile(t, root, "value.go", "package p\nfunc value() int { return 1 }\n")
	tests := "package p\nimport \"testing\"\nfunc TestDirect(t *testing.T) { _ = value() }\nfunc TestEdit(t *testing.T) { t.Log(1) }\nfunc TestUnrelated(t *testing.T) {}\n"
	writeValidationFile(t, root, "value_test.go", tests)
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "baseline"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	writeValidationFile(t, root, "value.go", "package p\nfunc value() int { return 2 }\n")
	writeValidationFile(t, root, "value_test.go", strings.Replace(tests, "t.Log(1)", "t.Log(2)", 1))
	t.Setenv("TEST_SYMBOLS", "value_test.go:TestUnrelated")
	for _, tc := range []struct {
		base  string
		files []string
		want  string
	}{
		{"HEAD", nil, "value_test.go|value_test.go:TestDirect value_test.go:TestEdit"},
		{"", nil, "|"},
		{"", []string{"value_test.go"}, "value_test.go|"},
	} {
		req := repokit.ValidationRequest{Repository: root, Checks: []string{"test"}, Base: tc.base, Files: tc.files}
		report, err := repokit.Validate(t.Context(), req)
		if err != nil || !report.Passed {
			t.Fatal(report, err)
		}
		if got := strings.TrimSpace(report.Components[0].Checks[0].Stdout); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}
