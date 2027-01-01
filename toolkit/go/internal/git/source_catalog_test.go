package git_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	repogit "github.com/compforge/repokit/toolkit/go/internal/git"
)

// +case=The catalog may be larger than the source budget. Reusing bytes is free and a failed read cannot evict them.
// +link=repo://docs/codegraph.md
func TestSourceCatalogBudgets(t *testing.T) {
	root := fixture(t)
	put(t, root, "first", "1234")
	put(t, root, "second", "ab")
	put(t, root, "ignored.ts", "excluded")
	if err := os.Symlink("first", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	repo, err := repogit.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	repo.MaxFiles = 1
	repo.MaxSnapshotBytes = 4
	c, err := repo.OpenSources(t.Context(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if n, b := c.Stats(); n != 0 || b != 0 {
		t.Fatal(n, b)
	}
	for _, path := range []string{"link", "ignored.ts", "../first"} {
		if _, err := c.Read(t.Context(), path); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	for range 2 {
		data, err := c.Read(t.Context(), "first")
		if err != nil || string(data) != "1234" {
			t.Fatal(string(data), err)
		}
	}
	if _, err := c.Read(t.Context(), "second"); err == nil || !strings.Contains(err.Error(), "file budget") {
		t.Fatal(err)
	}
	repo.MaxFiles = 2
	if _, err := c.Read(t.Context(), "second"); err == nil || !strings.Contains(err.Error(), "byte budget") {
		t.Fatal(err)
	}
	if n, b := c.Stats(); n != 1 || b != 4 {
		t.Fatal(n, b)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Read(ctx, "first"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// +case=Recheck the actual read set, including rewrites that preserve both size and modification time.
func TestSourceCatalogWorkingTree(t *testing.T) {
	root := fixture(t)
	put(t, root, "file", "first")
	repo, err := repogit.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	c, err := repo.OpenSources(t.Context(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	file := filepath.Join(root, "file")
	stat, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(t.Context(), "file"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "file", "other")
	if err := os.Chtimes(file, stat.ModTime(), stat.ModTime()); err != nil {
		t.Fatal(err)
	}
	if data, err := c.Read(t.Context(), "file"); err != nil || string(data) != "first" {
		t.Fatal(string(data), err)
	}
	if err := c.Verify(t.Context()); err == nil || !strings.Contains(err.Error(), "snapshot changed") {
		t.Fatal(err)
	}
	c2, err := repo.OpenSources(t.Context(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	put(t, root, "added.ts", "export function run(){}")
	if err := c2.Verify(t.Context()); err == nil {
		t.Fatal("new candidate escaped catalog verification")
	}
}

// +case=A later index update cannot redirect lazy reads to other bytes.
func TestSourceCatalogIndex(t *testing.T) {
	root := fixture(t)
	put(t, root, "file", "index")
	gitCommand(t, root, "add", "file")
	repo, err := repogit.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	c, err := repo.OpenSources(t.Context(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	put(t, root, "file", "later")
	gitCommand(t, root, "add", "file")
	if data, err := c.Read(t.Context(), "file"); err != nil || string(data) != "index" {
		t.Fatal(string(data), err)
	}
	if err := c.Verify(t.Context()); err == nil {
		t.Fatal("index change was missed")
	}
}
