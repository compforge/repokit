package repokit_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// +case:id=graph_directory_pruning,desc=`Excluded or out-of-scope subtrees contain unavailable ignore rules`,expect=`Only admitted directories load rules; omitted material consumes no document budget`
func TestGraphDirectoryPruningPrecedesIgnoreReads(t *testing.T) {
	for _, tc := range []struct {
		name, rule, ignored string
		selectPath          string
		excluded            []cg.Tag
		tagRules            []cg.TagRule
	}{
		{name: "tooling tag", ignored: ".codex", excluded: []cg.Tag{cg.ToolingTag}},
		{name: "dependency tag", ignored: "node_modules", excluded: []cg.Tag{cg.DependencyTag}},
		{name: "fixture tag", ignored: "testdata", excluded: []cg.Tag{cg.TestFixtureTag}},
		{name: "replacement directory tag", ignored: "blocked", excluded: []cg.Tag{cg.GeneratedTag}, tagRules: []cg.TagRule{{Name: cg.GeneratedTag, Pattern: `^blocked$`}}},
		{name: "parent ignore", rule: "blocked/\n", ignored: "blocked"},
		{name: "nested parent ignore", rule: "blocked/\n", ignored: "nested/blocked", selectPath: "nested"},
		{name: "scope selection", ignored: "outside", selectPath: "main.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"main.go": "package p\nfunc Main(){}\n", tc.ignored + "/bad.go": "invalid source"}
			if tc.selectPath == "nested" {
				files["nested/main.go"] = files["main.go"]
				delete(files, "main.go")
			}
			if tc.rule != "" {
				name := ".gitignore"
				if tc.selectPath == "nested" {
					name = "nested/.gitignore"
				}
				files[name] = tc.rule
			}
			source := graphMemory(files)
			unavailable := tc.ignored + "/.gitignore"
			source.catalog = append(source.catalog, repokit.SourceFile{Path: unavailable, Size: -1})
			opts := sourceGraphOptions()
			opts.CodeGraph.MaxDocuments = 1
			opts.CodeGraph.TagRules = tc.tagRules
			opts.CodeGraph.Admission = &cg.AdmissionPolicy{ExcludedTags: tc.excluded}
			if tc.name == "scope selection" {
				opts.CodeGraph.Scope = []string{tc.selectPath}
			}
			got, err := repokit.GraphFromSource(context.Background(), source, opts)
			if err != nil {
				t.Fatal(err)
			}
			if got.Documents != 1 || len(got.InputDiagnostics) != 0 {
				t.Fatalf("unexpected coverage: %+v", got)
			}
			for name, reads := range source.reads {
				if reads != 0 && strings.HasPrefix(name, tc.ignored+"/") {
					t.Fatalf("excluded material read: %s", name)
				}
			}
			if slices.Contains(source.directories, tc.ignored) {
				t.Fatal("excluded directory entered", source.directories)
			}
			if source.reads[unavailable] != 0 {
				t.Fatal("unavailable rule read")
			}
		})
	}
}

func TestGraphDirectoryRulesPreserveNegationAndReadOnce(t *testing.T) {
	source := graphMemory(map[string]string{
		".gitignore":           "tree/*\n!tree/keep/\n",
		"tree/keep/.gitignore": "*.go\n!keep.go\n",
		"tree/keep/keep.go":    "package p\nfunc Keep(){}\n",
		"tree/keep/drop.go":    "invalid source",
		"tree/drop/bad.go":     "invalid source",
	})
	source.catalog = append(source.catalog, repokit.SourceFile{Path: "tree/drop/.gitignore", Size: -1})
	opts := sourceGraphOptions()
	opts.Select = nil
	got, err := repokit.GraphFromSource(context.Background(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Sources["tree/keep/keep.go"]; !ok {
		t.Fatal("negated descendant omitted")
	}
	for _, name := range []string{"tree/drop/.gitignore", "tree/drop/bad.go", "tree/keep/drop.go"} {
		if source.reads[name] != 0 {
			t.Fatalf("ignored material read: %s", name)
		}
		if _, ok := got.Sources[name]; ok {
			t.Fatalf("ignored material admitted: %s", name)
		}
	}
	for _, name := range []string{".gitignore", "tree/keep/.gitignore"} {
		if source.reads[name] != 1 {
			t.Fatalf("rule %s read %d times", name, source.reads[name])
		}
	}
}

func TestGraphRequiredIgnoreRulesFailExplicitly(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		want string
	}{
		{"unavailable", -1, "exceeds byte limit"},
		{"oversized", 4097, "exceeds byte limit"},
		{"unreadable", 1, "read snapshot ignore file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := graphMemory(map[string]string{"selected/main.go": "package p\nfunc Main(){}\n"})
			source.catalog = append(source.catalog, repokit.SourceFile{Path: ".gitignore", Size: tc.size})
			_, err := repokit.GraphFromSource(context.Background(), source, sourceGraphOptions())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), ".gitignore") {
				t.Fatalf("missing rule failure: %v", err)
			}
			if source.reads["selected/main.go"] != 0 {
				t.Fatal("source loaded before required ignore rules")
			}
		})
	}
}

func TestGraphIgnoreMetadataHasAggregateByteLimit(t *testing.T) {
	source := graphMemory(map[string]string{".gitignore": "# root\n", "sub/.gitignore": "# nested\n", "sub/main.go": "package p\n"})
	opts := sourceGraphOptions()
	opts.CodeGraph.MaxSourceBytes = 10
	_, err := repokit.GraphFromSource(context.Background(), source, opts)
	if err == nil || !strings.Contains(err.Error(), "total byte limit") {
		t.Fatalf("unbounded ignore metadata: %v", err)
	}
	if source.reads["sub/.gitignore"] != 0 {
		t.Fatal("over-budget rule was read")
	}
}

// +case:id=graph_source_admission_parity,desc=`The same tracked files are observed through commit, index and directory sources`,expect=`Explicit graph admission selects the same material across input adapters`
func TestGraphSourceAdaptersShareDirectoryAdmission(t *testing.T) {
	root := fixture(t)
	for _, name := range []string{".domain/core.go", ".idea/core.go", "testdata/example.go", "custom_tools/core.go"} {
		put(t, root, name, "package p\nfunc Core(){}\n")
	}
	git(t, root, "add", ".")
	git(t, root, "commit", "-qm", "material catalog")
	for _, tagRules := range [][]cg.TagRule{{}, {{Name: cg.ToolingTag, Pattern: `^custom_tools$`}}} {
		var want []string
		for _, req := range []repokit.InputRequest{{Repository: root, Head: "HEAD"}, {Repository: root, Staged: true}, {Repository: root}} {
			source, err := repokit.OpenGraphSource(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			opts := sourceGraphOptions()
			opts.CodeGraph.MaxDocuments = 100
			opts.CodeGraph.TagRules = tagRules
			opts.CodeGraph.Admission = &cg.AdmissionPolicy{ExcludedTags: []cg.Tag{cg.ToolingTag}}
			got, err := repokit.GraphFromSource(context.Background(), source, opts)
			if err != nil {
				t.Fatal(err)
			}
			names := make([]string, 0, len(got.Sources))
			for name := range got.Sources {
				names = append(names, name)
			}
			sort.Strings(names)
			if want == nil {
				want = names
			} else if !reflect.DeepEqual(names, want) {
				t.Fatalf("input %+v: %v, want %v", req, names, want)
			}
			for _, name := range []string{".domain/core.go", ".idea/core.go", "testdata/example.go"} {
				if !slices.Contains(names, name) {
					t.Fatalf("implicit source exclusion: %s", name)
				}
			}
			if slices.Contains(names, "custom_tools/core.go") != (len(tagRules) == 0) {
				t.Fatal("replacement tag rules ignored")
			}
		}
	}
}

// +case:id=graph_prunes_filesystem_entry,desc=`An excluded dependency directory is unreadable`,expect=`Graph construction never opens the directory and still publishes admitted source`
func TestGraphPrunesBeforeFilesystemDirectoryRead(t *testing.T) {
	for _, tc := range []struct {
		name, blocked, ignore string
		excluded              []cg.Tag
		scope                 []string
	}{
		{name: "tag", blocked: "node_modules", excluded: []cg.Tag{cg.DependencyTag}},
		{name: "ignore", blocked: "ignored", ignore: "ignored/\n"},
		{name: "scope", blocked: "outside", scope: []string{"keep.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "keep.go", "package p\nfunc Keep(){}\n")
			put(t, root, tc.blocked+"/unreachable.go", "invalid source")
			if tc.ignore != "" {
				put(t, root, ".gitignore", tc.ignore)
			}
			blocked := filepath.Join(root, tc.blocked)
			if err := os.Chmod(blocked, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
			source, err := repokit.OpenGraphSource(context.Background(), repokit.InputRequest{Repository: root})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := source.ReadDirectory(context.Background(), tc.blocked); err == nil {
				t.Skip("filesystem does not enforce directory read permissions")
			}
			opts := sourceGraphOptions()
			opts.CodeGraph.Scope = tc.scope
			opts.CodeGraph.Admission = &cg.AdmissionPolicy{ExcludedTags: tc.excluded}
			got, err := repokit.GraphFromSource(context.Background(), source, opts)
			if err != nil {
				t.Fatal(err)
			}
			if got.Documents != 1 || len(got.InputDiagnostics) != 0 {
				t.Fatalf("unexpected coverage: %+v", got)
			}
			if _, ok := got.Sources["keep.go"]; !ok {
				t.Fatal("admitted source missing")
			}
			opts.CodeGraph.Scope = nil
			opts.CodeGraph.Admission = &cg.AdmissionPolicy{}
			if tc.ignore == "" {
				if _, err := repokit.GraphFromSource(context.Background(), source, opts); !errors.Is(err, fs.ErrPermission) {
					t.Fatalf("admitted directory failure hidden: %v", err)
				}
			}
		})
	}
}

func TestSourceTreeKeepsDetachedImmediateChildren(t *testing.T) {
	files := []repokit.SourceFile{{Path: "a/b/main.go", Size: 10}, {Path: "a/config", Size: -1}, {Path: "root.go", Size: 4}}
	tree, err := repokit.NewSourceTree(files)
	if err != nil {
		t.Fatal(err)
	}
	files[0].Path = "changed.go"
	ctx := context.Background()
	root, err := tree.ReadDirectory(ctx, ".")
	if err != nil || !slices.Equal(root.Directories, []string{"a"}) || len(root.Documents) != 1 || root.Documents[0].Path != "root.go" {
		t.Fatalf("root: %+v %v", root, err)
	}
	root.Directories[0] = "mutated"
	root.Documents[0].Path = "mutated"
	root, err = tree.ReadDirectory(ctx, ".")
	if err != nil || root.Directories[0] != "a" || root.Documents[0].Path != "root.go" {
		t.Fatal("directory entries shared mutable state")
	}
	a, err := tree.ReadDirectory(ctx, "a")
	if err != nil || !slices.Equal(a.Directories, []string{"a/b"}) || len(a.Documents) != 1 || a.Documents[0].Size != -1 {
		t.Fatalf("a: %+v %v", a, err)
	}
	b, err := tree.ReadDirectory(ctx, "a/b")
	if err != nil || len(b.Directories) != 0 || len(b.Documents) != 1 || b.Documents[0].Path != "a/b/main.go" {
		t.Fatalf("b: %+v %v", b, err)
	}
	if _, err := tree.ReadDirectory(ctx, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestLiveGraphSourceStopsAtNestedCheckout(t *testing.T) {
	ctx := context.Background()
	root := fixture(t)
	put(t, root, "embedded/vendor.go", "package dep\nfunc Run() {}\n")
	git(t, filepath.Join(root, "embedded"), "init", "-q")
	source, err := repokit.OpenGraphSource(ctx, repokit.InputRequest{Repository: root})
	if err != nil {
		t.Fatal(err)
	}
	result, err := repokit.GraphFromSource(ctx, source, sourceGraphOptions())
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := result.Sources["embedded/vendor.go"]; exists {
		t.Fatal("graph read a source file from another checkout")
	}
	if _, exists := result.Sources["main.go"]; !exists {
		t.Fatal("graph did not read the parent checkout source")
	}
}
