package codegraph

import (
	"context"
	"reflect"
	"slices"
	"testing"

	shared "github.com/compforge/codegraph"
)

func TestManifestContextKeepsVersionAndConsumerConfig(t *testing.T) {
	for _, module := range []string{"example.com/before", "example.com/after"} {
		files := map[string][]byte{
			"go.mod":         []byte("module " + module + "\nreplace example.com/dep => ./local\n"),
			"nested/go.mod":  []byte("module example.com/nested\n"),
			"main.go":        []byte("package main\nfunc main() {}\n"),
			"package.json":   []byte(`{"name":"@example/work","exports":"./main.ts","packageManager":"pnpm@10"}`),
			"pyproject.toml": []byte("[project]\nname = 'example-work'\nversion = '1.0'\n"),
		}
		graph, _, err := buildManifests(context.Background(), files)
		if err != nil {
			t.Fatal(err)
		}
		if got := GoModules(graph); !reflect.DeepEqual(got, map[string]string{".": module, "nested": "example.com/nested"}) {
			t.Fatalf("modules: %+v", got)
		}
		for _, name := range []string{"go.mod", "package.json", "pyproject.toml"} {
			document, ok := graph.Document(name)
			if !ok || !slices.Contains(document.Tags, shared.ManifestTag) || document.Manifest == nil {
				t.Fatalf("document %s: %+v", name, document)
			}
			if Language(name) != "" {
				t.Fatalf("manifest became source: %s", name)
			}
		}
		b, err := NewBuilder(context.Background(), BuildOptions{Files: files, MaxFiles: 1, MaxDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		if b.resolver.modules["."] != module || !slices.Equal(b.resolver.packages["@example/work"], []string{"."}) {
			t.Fatalf("resolver: %+v", b.resolver)
		}
		if err := b.Add(context.Background(), "main.go"); err != nil {
			t.Fatal(err)
		}
		result := b.Result()
		if !reflect.DeepEqual(result.ParsedFiles, []string{"main.go"}) {
			t.Fatalf("manifest consumed source budget: %+v", result.ParsedFiles)
		}
		found := false
		for _, issue := range result.Diagnostics {
			if issue.Code == "unsupported_config" && issue.Path == "go.mod" {
				found = true
			}
		}
		if !found {
			t.Fatalf("lost local replace limitation: %+v", result.Diagnostics)
		}
	}
}

func TestInvalidManifestDoesNotInventIdentity(t *testing.T) {
	files := map[string][]byte{"go.mod": []byte("module example.com/app\ninvalid directive\n"), "package.json": []byte(`{"name":`)}
	graph, _, err := buildManifests(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	document, ok := graph.Document("package.json")
	if !ok || !slices.Contains(document.Tags, shared.ManifestTag) {
		t.Fatalf("lost manifest identity: %+v", document)
	}
	b, err := NewBuilder(context.Background(), BuildOptions{Files: files, MaxFiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.resolver.modules) != 0 || len(b.resolver.packages) != 0 {
		t.Fatal("invalid configuration resolved as a package")
	}
}

func TestSourceProjectionContainsDeclarationsNotUses(t *testing.T) {
	source, _ := sourceFacts(t, "app.ts", []byte("import {work} from './dep'; export function run(){work();}\n"))
	if len(source.Symbols) != 1 || source.Symbols[0].Name != "run" {
		t.Fatalf("symbols: %+v", source.Symbols)
	}
}

func TestGoModuleSemanticsDoNotDependOnTags(t *testing.T) {
	g, _, err := shared.Analyze(context.Background(), "s", []shared.Document{{Path: "go.mod", Content: []byte("module example.com/app\n")}}, shared.Options{TagRules: []shared.TagRule{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := GoModules(g); !reflect.DeepEqual(got, map[string]string{".": "example.com/app"}) {
		t.Fatal(got)
	}
}

// +case:id=output_workset,expect=`Only the mapped source consumes workset budget and a scoped-out candidate cannot bind a call`
func TestOutputMappingWorkset(t *testing.T) {
	const caller = "tests/run.mjs"
	const source = "src/work.ts"
	files := map[string][]byte{
		caller:                             []byte("import {work} from '../dist/work.js'; export function run(){return work()}"),
		source:                             []byte("export function work(){}"),
		"tsconfig.json":                    []byte(`{"compilerOptions":{"rootDir":"src","outDir":"dist"}}`),
		"node_modules/other/tsconfig.json": []byte(`{"compilerOptions":{"rootDir":"src","outDir":"../../dist"}}`),
	}
	req := BuildRequest{BuildOptions: BuildOptions{Files: files, Kinds: []Kind{Imports, Calls}, MaxFiles: 2, MaxDepth: 1}, FilesToExpand: []string{caller}}
	check := func(wantBound bool) {
		t.Helper()
		got, err := Build(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		edges := got.Index.Outgoing(caller)
		if !slices.ContainsFunc(edges, func(e Relation) bool {
			return e.Kind == Imports && e.To == source && e.Basis == "typescript_output" && e.Confidence == Constrained
		}) {
			t.Fatalf("missing constrained import: %+v", edges)
		}
		run := got.Graph.Find(caller, shared.Function, "run")[0]
		calls := got.Graph.RelationsFrom(run.ID, shared.Calls)
		if wantBound {
			if !slices.Equal(got.ParsedFiles, []string{source, caller}) || len(calls) != 1 || calls[0].Target != got.Graph.Find(source, shared.Function, "work")[0].ID {
				t.Fatalf("parsed=%v calls=%v diagnostics=%v", got.ParsedFiles, calls, got.Diagnostics)
			}
		} else if !slices.Equal(got.ParsedFiles, []string{caller}) || len(calls) != 0 || !slices.ContainsFunc(got.Diagnostics, func(d Diagnostic) bool { return d.Code == "source_scope" && d.Path == source }) {
			t.Fatalf("scope leaked: %+v %v %v", got.ParsedFiles, calls, got.Diagnostics)
		}
	}
	check(true)
	req.SourceFiles = map[string]bool{caller: true}
	check(false)
}

// +case:id=conditional_entry,expect=`A single captured alternative remains exploration evidence when the active export condition is unknown`
func TestConditionalPackageCandidateCannotBind(t *testing.T) {
	files := map[string][]byte{
		"app.ts":           []byte("import {work} from 'lib'; export function run(){return work()}"),
		"lib/package.json": []byte(`{"name":"lib","exports":{".":{"import":"./index.ts","require":"./missing.cjs"}}}`),
		"lib/index.ts":     []byte("export function work(){}"),
	}
	got, err := Build(t.Context(), BuildRequest{BuildOptions: BuildOptions{Files: files, Kinds: []Kind{Imports, Calls}, MaxFiles: 2, MaxDepth: 1}, FilesToExpand: []string{"app.ts"}})
	if err != nil {
		t.Fatal(err)
	}
	edges := got.Index.Outgoing("app.ts")
	if !slices.ContainsFunc(edges, func(e Relation) bool { return e.Kind == Imports && e.To == "lib/index.ts" && e.Confidence == Weak }) {
		t.Fatalf("missing export candidate: %+v", edges)
	}
	run := got.Graph.Find("app.ts", shared.Function, "run")[0]
	if calls := got.Graph.RelationsFrom(run.ID, shared.Calls); len(calls) != 0 {
		t.Fatalf("conditional export selected: %v", calls)
	}
}
