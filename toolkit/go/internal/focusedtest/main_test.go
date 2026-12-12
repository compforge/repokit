package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackageFilter(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ file, decl, want string }{
		{"direct_test.go", "func TestDirect(t *testing.T) {}\nfunc TestDirectExtra(t *testing.T) {}", "^(TestDirect|TestDirectExtra)$"},
		{"shared_test.go", "func helper() {}", ""},
		{"fixture_test.go", "var fixture = 1", ""},
		{"setup_test.go", "func TestMain(m *testing.M) {}", ""},
		{"source.go", "func Work() {}", ""},
	} {
		path := filepath.Join(dir, tc.file)
		if err := os.WriteFile(path, []byte("package p\nimport \"testing\"\n"+tc.decl), 0600); err != nil {
			t.Fatal(err)
		}
		files := []string{path}
		if tc.want == "" {
			files = append(files, filepath.Join(dir, "direct_test.go"))
		}
		if got := testFilter(files, nil); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.file, got, tc.want)
		}
	}
}

// +case=An unchanged helper does not widen a changed test. A changed helper includes callers in sibling files and setup falls back to the package.
// +link=repo://docs/validation.md#测试选择与耗时
func TestSymbolFilter(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "selected_test.go")
	sibling := filepath.Join(dir, "sibling_test.go")
	for path, source := range map[string]string{
		file:    "package p\nfunc TestOne(t *testing.T) { helper() }\nfunc TestOther(t *testing.T) {}\nfunc helper() {}\nfunc setup() {}\nfunc TestMain(m *testing.M) {setup()}\nvar fixture = 3\n",
		sibling: "package p\nfunc wrapper() { do(helper) }\nfunc TestTwo(t *testing.T) { wrapper() }\n",
	} {
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, want string
	}{
		{"TestOne", "^(TestOne)$"},
		{"helper", "^(TestOne|TestTwo)$"},
		{"setup", ""},
		{"fixture", ""},
		{"TestMain", ""},
		{"removed", ""},
	} {
		if got := testFilter([]string{file}, map[string][]string{file: {tc.name}}); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := testFilter([]string{file, sibling}, map[string][]string{file: {"TestOne"}}); got != "" {
		t.Errorf("missing sibling evidence narrowed package to %q", got)
	}
}
