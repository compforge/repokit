package codegraph

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestReverseEvidenceAndKinds(t *testing.T) {
	g := NewImpactIndex()
	for _, edge := range []Relation{
		{From: "a", To: "seed", Kind: Calls, File: "a.py", Line: 4},
		{From: "b", To: "seed", Kind: Imports},
		{From: "consumer", To: "b", Kind: Imports},
		{From: "consumer", To: "a", Kind: Imports},
		{From: "seed", To: "consumer", Kind: Calls},
		{From: "owner", To: "seed", Kind: Contains},
	} {
		g.AddRelation(edge)
		g.AddRelation(edge)
	}
	routes := g.Reverse([]string{"seed"}, []Kind{Calls, Imports})
	if _, ok := routes["owner"]; ok {
		t.Fatal("ownership became impact")
	}
	if got := routes["consumer"]; !reflect.DeepEqual(got.Nodes, []string{"consumer", "a", "seed"}) || len(got.Relations) != 2 || got.Relations[1].Line != 4 {
		t.Fatalf("path: %+v", got)
	}
	if len(g.Reverse([]string{"seed"}, nil)) != 1 {
		t.Fatal("empty relation set traversed edges")
	}
	if len(g.Incoming("seed")) != 3 {
		t.Fatal("duplicate edges")
	}
	if len(g.Nodes) != 5 {
		t.Fatal(g.Nodes)
	}
}

func TestBuildOnlyRequestedImportClosure(t *testing.T) {
	files := map[string][]byte{
		"src/math.py": []byte("def value():\n    return 1\n"),
		"src/api.py":  []byte("from .math import value\n"),
		"client.py":   []byte("from .src.api import value\n"),
	}
	for i := 0; i < 500; i++ {
		files[fmt.Sprintf("unrelated/%d.py", i)] = []byte("broken syntax (((")
	}
	got, err := Build(context.Background(), BuildRequest{BuildOptions: BuildOptions{Files: files, Kinds: []Kind{Contains, Imports}, MaxDepth: 8, MaxFiles: 10}, FilesToExpand: []string{"src/math.py", "client.py"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.ParsedFiles, []string{"client.py", "src/api.py", "src/math.py"}) || len(got.Diagnostics) != 0 {
		t.Fatalf("%+v", got)
	}
	if _, ok := got.Index.Reverse([]string{SymbolID("src/math.py", "value")}, []Kind{Imports})["client.py"]; !ok {
		t.Fatal("missing indirect import")
	}
	for _, node := range got.Index.Nodes {
		for _, edge := range got.Index.Outgoing(node.ID) {
			if _, ok := got.Index.Nodes[edge.To]; !ok {
				t.Fatalf("dangling edge: %+v", edge)
			}
		}
	}
}

func TestBuildLimitsKeepKnownBoundary(t *testing.T) {
	for _, req := range []BuildRequest{
		{BuildOptions: BuildOptions{MaxDepth: 0, MaxFiles: 10}},
		{BuildOptions: BuildOptions{MaxDepth: 10, MaxFiles: 1}},
	} {
		req.Files = map[string][]byte{"a.py": []byte("from .b import value\n"), "b.py": []byte("def value(): pass\n")}
		req.FilesToExpand = []string{"a.py"}
		req.Kinds = []Kind{Imports}
		got, err := Build(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.ParsedFiles, []string{"a.py"}) || len(got.Diagnostics) != 1 || got.Diagnostics[0].Path != "b.py" {
			t.Fatalf("%+v", got)
		}
		if _, ok := got.Index.Reverse([]string{"b.py"}, []Kind{Imports})["a.py"]; !ok {
			t.Fatal("lost known boundary edge")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, BuildRequest{BuildOptions: BuildOptions{MaxFiles: 1}, FilesToExpand: []string{"a.py"}}); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestAmbiguousImportKeepsWeakEdges(t *testing.T) {
	got, err := Build(context.Background(), BuildRequest{BuildOptions: BuildOptions{Files: map[string][]byte{
		"a.ts": []byte("export const a=1"), "a.js": []byte("export const a=2"),
		"client.ts": []byte("import {a} from './a'"),
	}, Kinds: []Kind{Imports}, MaxFiles: 10, MaxDepth: 3}, FilesToExpand: []string{"client.ts"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Diagnostics) != 0 || len(got.Index.Outgoing("client.ts")) == 0 || len(got.ParsedFiles) != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestRelationScopeDoesNotExpandGoPackage(t *testing.T) {
	got, err := Build(context.Background(), BuildRequest{BuildOptions: BuildOptions{Files: map[string][]byte{
		"a.go": []byte("package demo\nfunc A() {}\n"), "b.go": []byte("package demo\nfunc B() {}\n"),
	}, Kinds: []Kind{Contains}, MaxDepth: 0, MaxFiles: 10}, FilesToExpand: []string{"a.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.ParsedFiles, []string{"a.go"}) {
		t.Fatal(got.ParsedFiles)
	}
	if len(got.Index.Reverse([]string{"missing.go"}, []Kind{Imports})) != 0 {
		t.Fatal("unknown node became a path")
	}
	if got.Index.Nodes[SymbolID("a.go", "A")].StartLine != 2 {
		t.Fatal("lost declaration location")
	}
}

// Forward lookup is only used in fixtures. Production traverses dependencies in reverse.
func (g *ImpactIndex) Outgoing(id string) []Relation {
	var out []Relation
	for _, edges := range g.incoming {
		for _, edge := range edges {
			if edge.From == id {
				out = append(out, cloneRelation(edge))
			}
		}
	}
	slices.SortFunc(out, compareRelations)
	return out
}

func TestBuildOnlyExpandsRepositoryImports(t *testing.T) {
	req := BuildRequest{
		BuildOptions: BuildOptions{
			Files: map[string][]byte{
				"client.ts":                    []byte("import { work } from '@example/lib'; import { run } from '@external/sdk'; import './node_modules/direct/index'; export function main() { work(); run(); }"),
				"packages/lib/package.json":    []byte(`{"name":"@example/lib","exports":"./index.ts"}`),
				"packages/lib/index.ts":        []byte("export function work() {}"),
				".pnpm-store/sdk/package.json": []byte(`{"name":"@external/sdk","exports":"./index.ts"}`),
				".pnpm-store/sdk/index.ts":     []byte("export function run() {}"),
				"node_modules/direct/index.ts": []byte("export function direct() {}"),
			},
			Kinds:    []Kind{Imports, Calls},
			MaxFiles: 2,
			MaxDepth: 1,
		},
		FilesToExpand: []string{"client.ts"},
	}
	built, err := Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(built.ParsedFiles, []string{"client.ts", "packages/lib/index.ts"}) {
		t.Fatalf("parsed=%v diagnostics=%+v", built.ParsedFiles, built.Diagnostics)
	}
	if len(built.Diagnostics) != 1 || built.Diagnostics[0].Code != "unresolved_call" || built.Diagnostics[0].Message != "run" {
		t.Fatalf("diagnostics=%+v", built.Diagnostics)
	}
	if edges := built.Index.Outgoing("client.ts"); len(edges) == 0 {
		t.Fatal("workspace package import did not bind")
	} else {
		for _, edge := range edges {
			if got := built.Index.Nodes[edge.To].File; got != "packages/lib/index.ts" {
				t.Fatalf("import bound outside the repository sources: %+v", edge)
			}
		}
	}
}

func TestBuildGoImportsFollowNestedModuleIdentity(t *testing.T) {
	req := BuildRequest{
		BuildOptions: BuildOptions{
			Files: map[string][]byte{
				"go.mod":                []byte("module example.org/app\n"),
				"client.go":             []byte("package app\nimport _ \"example.org/app/nested/wrong\"\nimport _ \"example.org/lib/right\"\n"),
				"nested/go.mod":         []byte("module example.org/lib\n"),
				"nested/right/right.go": []byte("package right\n"),
				"nested/wrong/wrong.go": []byte("package wrong\n"),
			},
			Kinds: []Kind{Imports}, MaxFiles: 5, MaxDepth: 1,
		},
		FilesToExpand: []string{"client.go"},
	}
	built, err := Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(built.ParsedFiles, []string{"client.go", "nested/right/right.go"}) {
		t.Fatalf("parsed=%v diagnostics=%+v", built.ParsedFiles, built.Diagnostics)
	}
}
