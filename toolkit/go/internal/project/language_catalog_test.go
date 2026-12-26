package project

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"

	source "github.com/compforge/repokit/toolkit/go/internal/codegraph"
)

var updateLanguages = flag.Bool("update-language-catalog", false, "regenerate the TypeScript/Python filename catalogs from pinned Go dependencies")

// Probe the pinned frontend suffixes through RepoKit's declaration policy.
// The other SDKs only need the final extension, including for dotfiles.
func TestLanguageCatalog(t *testing.T) {
	catalog := map[string]string{}
	probes := map[string]string{}
	for _, ext := range []string{
		".go", ".py", ".pyi", ".pyw", ".ts", ".cts", ".mts", ".tsx",
		".js", ".jsx", ".mjs", ".cjs", ".es6", ".sjs", ".njs",
	} {
		if language := source.Language("source" + ext); language != "" {
			catalog[ext] = language
		}
		for _, path := range []string{"source" + ext, "nested/source" + strings.ToUpper(ext), "a.b.c.d.e" + ext, ext} {
			probes[path] = source.Language(path)
		}
	}
	for _, name := range []string{"go.mod", "pyproject.toml", "package.json", "tsconfig.json", "Makefile", "Main.java", "lib.rs", "main.cpp", "index.js.map", "a.ts/README"} {
		probes[name] = source.Language(name)
	}
	for path, value := range map[string]map[string]string{
		"../../../typescript/src/languages.json":         catalog,
		"../../../python/repokit/languages.json":         catalog,
		"../../../../conformance/inspect/languages.json": probes,
	} {
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, '\n')
		if *updateLanguages {
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		existing, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, existing) {
			t.Fatal("filename catalog drift: go test ./internal/project -run TestLanguageCatalog -update-language-catalog")
		}
	}
}
