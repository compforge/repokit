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
		if got := testFilter(files); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.file, got, tc.want)
		}
	}
}
