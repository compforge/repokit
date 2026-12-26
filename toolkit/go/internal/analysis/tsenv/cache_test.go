package tsenv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

func put(t *testing.T, dir, name, data string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, c *Cache, dir string, files map[string][]byte) (*cg.TypeScriptProject, *Report) {
	t.Helper()
	layout, err := project.Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	p, r, err := c.Load(t.Context(), dir, layout, files)
	if err != nil {
		t.Fatal(err)
	}
	return p, r
}

// +case=Workspace Components share a Depot. Workspace packages, fixtures,
// unrelated installations and links outside the Bin never enter the checker.
// +link=repo://docs/view.md
func TestWorkspaceRefresh(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{
		"package.json":                []byte(`{"workspaces":["packages/*"]}`),
		"packages/app/package.json":   []byte(`{"dependencies":{"@lib/ui":"1","local":"*","outside":"1","../escape":"1"}}`),
		"packages/other/package.json": []byte(`{"name":"local","devDependencies":{"@lib/ui":"1"}}`),
		"testdata/package.json":       []byte(`{"dependencies":{"fixture":"1"}}`),
	}
	for _, name := range []string{"@lib/ui", "local", "fixture"} {
		put(t, dir, "node_modules/"+name+"/package.json", `{"name":"`+name+`"}`)
		put(t, dir, "node_modules/"+name+"/index.d.ts", "export const v: number")
	}
	put(t, dir, "node_modules/@lib/ui/index.js", "throw Error()")
	put(t, dir, "node_modules/@lib/ui/node_modules/private/package.json", "{}")
	put(t, dir, "outside/package.json", `{"name":"outside"}`)
	put(t, dir, "outside/index.d.ts", "export const x: string")
	if err := os.Symlink("../outside", filepath.Join(dir, "node_modules/outside")); err != nil {
		t.Fatal(err)
	}
	var c Cache
	p, r := load(t, &c, dir, files)
	if p == nil || len(p.Files) != 2 || r.Packages != 1 || r.Bin != "node_modules" || r.ReusedFiles != 0 {
		t.Fatalf("project=%+v report=%+v", p, r)
	}
	_, r = load(t, &c, dir, files)
	if r.ReusedFiles != 2 {
		t.Fatal(r)
	}
	const decl = "@lib/ui/index.d.ts"
	put(t, dir, "node_modules/"+decl, "export const v: boolean")
	p, r = load(t, &c, dir, files)
	if p.Files[decl] != "export const v: boolean" || r.ReusedFiles != 1 {
		t.Fatal(p, r)
	}
	if err := os.Remove(filepath.Join(dir, "node_modules/"+decl)); err != nil {
		t.Fatal(err)
	}
	if p, r = load(t, &c, dir, files); p != nil || r.Skipped == "" {
		t.Fatal(p, r)
	}
	files["separate/package.json"] = []byte(`{"dependencies":{"@lib/ui":"2"}}`)
	if p, r = load(t, &c, dir, files); p != nil || r.Skipped != "multiple dependency bins" {
		t.Fatal(p, r)
	}
}

// +case=Only the exact Bun lock entry can supply a missing ambient type and its dependencies.
// +link=repo://docs/view.md
func TestLockedTypes(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	t.Setenv("BUN_INSTALL_CACHE_DIR", cache)
	files := map[string][]byte{
		"app/package.json":  []byte(`{"devDependencies":{"@types/runtime":"*","@types/other":"*"}}`),
		"app/tsconfig.json": []byte(`{"compilerOptions":{"types":["runtime"],},}`),
		"app/bun.lock":      []byte(`{"packages":{"@types/runtime":["@types/runtime@1.0.0", "", {}],"engine":["engine@2.0.0"],},}`),
	}
	put(t, cache, "@types/runtime@1.0.0@@@1/package.json", `{"name":"@types/runtime","version":"1.0.0","types":"./global.d.ts","dependencies":{"engine":"*"}}`)
	put(t, cache, "@types/runtime@1.0.0@@@1/global.d.ts", `import "engine"`)
	put(t, cache, "engine@2.0.0@@registry.npmjs.org@@@1/package.json", `{"name":"engine","version":"2.0.0"}`)
	put(t, cache, "engine@2.0.0@@registry.npmjs.org@@@1/index.d.mts", `export const x: number`)
	put(t, dir, "app/node_modules/@types/other/package.json", `{"name":"@types/other"}`)
	put(t, dir, "app/node_modules/@types/other/index.d.ts", "declare var other: string")
	var c Cache
	p, r := load(t, &c, dir, files)
	if p == nil || !slices.Equal(p.Roots, []string{"@types/runtime/global.d.ts"}) || p.Files["engine/index.d.mts"] == "" || r.BunPackages != 2 || r.Packages != 3 {
		t.Fatal(p, r)
	}
	for _, lock := range []string{`{"packages":{"@types/runtime":["@types/runtime@1.0.1"]}}`, `{}`, `invalid`} {
		files["app/bun.lock"] = []byte(lock)
		if p, r = load(t, &c, dir, files); p == nil || len(p.Roots) != 0 || r.BunPackages != 0 || r.Packages != 1 {
			t.Fatal(p, r)
		}
	}
}

func TestBoundedScan(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{"package.json": []byte(`{"dependencies":{"big":"*"}}`)}
	put(t, dir, "node_modules/big/package.json", `{"name":"big"}`)
	put(t, dir, "node_modules/big/index.d.ts", "")
	if err := os.Truncate(filepath.Join(dir, "node_modules/big/index.d.ts"), maxBytes+1); err != nil {
		t.Fatal(err)
	}
	var c Cache
	if p, r := load(t, &c, dir, files); p != nil || r.Skipped == "" {
		t.Fatal(p, r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	layout, err := project.Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Load(ctx, dir, layout, files); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
