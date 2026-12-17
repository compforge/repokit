package codegraph

import (
	"context"
	"reflect"
	"slices"
	"testing"

	shared "github.com/compforge/codegraph"
)

func TestLanguageRequiresDeclarationCapability(t *testing.T) {
	for file, want := range map[string]string{
		"main.go": "go", "Main.java": "java", "main.rs": "rust",
		"data.json": "", "README.md": "", "unknown.repokit": "",
	} {
		if got := Language(file); got != want {
			t.Fatalf("Language(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestSharedSourceExposesOutlineLanguagesAsPartial(t *testing.T) {
	source, _ := sourceFacts(t, "Main.java", []byte("class Main { void run() {} }"))
	if source.Language != "java" || len(source.Symbols) != 2 || source.Symbols[0].Kind != "class" || source.Symbols[1].Kind != "method" {
		t.Fatalf("source = %+v", source)
	}
	if len(source.Diagnostics) != 1 || source.Diagnostics[0].Code != "unsupported_resolution" {
		t.Fatalf("issues = %+v", source.Diagnostics)
	}
}

func TestSharedSourceMapsDeclarationsAndExactCalls(t *testing.T) {
	source := []byte(`package sample
type Box struct { Value int }
func (b Box) Run() { Work() }
func Work() {}
`)
	facts, index := sourceFacts(t, "sample.go", source)
	wantSymbols := []Symbol{
		{QualifiedName: "Box", Name: "Box", Kind: "struct", StartLine: 2, EndLine: 2},
		{QualifiedName: "Box.Value", Name: "Value", Kind: "field", StartLine: 2, EndLine: 2},
		{QualifiedName: "Box.Run", Name: "Run", Kind: "method", StartLine: 3, EndLine: 3},
		{QualifiedName: "Work", Name: "Work", Kind: "function", StartLine: 4, EndLine: 4},
	}
	if !reflect.DeepEqual(facts.Symbols, wantSymbols) {
		t.Fatalf("symbols = %+v, want %+v", facts.Symbols, wantSymbols)
	}
	if facts.parents["Box.Value"] != "Box" || facts.parents["Box.Run"] != "Box" {
		t.Fatalf("parents = %+v", facts.parents)
	}
	calls := slices.DeleteFunc(index.Outgoing(SymbolID("sample.go", "Box.Run")), func(r Relation) bool { return r.Kind != Calls })
	if len(calls) != 1 || calls[0].From != SymbolID("sample.go", "Box.Run") || calls[0].To != SymbolID("sample.go", "Work") || calls[0].Line != 3 || calls[0].Confidence != Exact || calls[0].ID == "" || calls[0].Location.Path != "sample.go" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestSharedSourceKeepsConsumerImportsAndFiltersResolverDiagnostics(t *testing.T) {
	source := []byte("from .missing import work\ndef entry():\n    work()\n")
	extractor, err := shared.NewExtractor(shared.ExtractionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := extractor.Extract(context.Background(), shared.Document{Path: "pkg/app.py", Content: source})
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Imports) != 1 || facts.Imports[0].From != "missing" || !reflect.DeepEqual(facts.Imports[0].Names, []string{"work"}) {
		t.Fatalf("imports = %+v", facts.Imports)
	}
	for _, issue := range facts.Issues {
		if issue.Code == "unresolved_import" || issue.Code == "unresolved_call" {
			t.Fatalf("single-file resolver diagnostic leaked: %+v", facts.Issues)
		}
	}
}

// +case=Sequential definitions leave one binding, while a branch can supply two distinct function values.
func TestSharedSourcePythonCallConfidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		source     string
		targets    []string
		confidence Confidence
	}{
		{"redefinition", `def work(): pass
def work(): pass
def entry():
    work()
`, []string{SymbolID("app.py", "work")}, Exact},
		{"branch", `def left(): pass
def right(): pass
def entry(flag):
    if flag:
        work = left
    else:
        work = right
    work()
`, []string{SymbolID("app.py", "left"), SymbolID("app.py", "right")}, Constrained},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts, index := sourceFacts(t, "app.py", []byte(tc.source))
			if len(facts.Diagnostics) != 0 {
				t.Fatalf("diagnostics: %+v", facts.Diagnostics)
			}
			var targets []string
			for _, call := range index.Outgoing(SymbolID("app.py", "entry")) {
				if call.Kind != Calls || call.Confidence != tc.confidence {
					t.Fatalf("want %s call, got %+v", tc.confidence, call)
				}
				targets = append(targets, call.To)
			}
			slices.Sort(targets)
			if !slices.Equal(targets, tc.targets) {
				t.Fatalf("targets = %v, want %v", targets, tc.targets)
			}
		})
	}
}

func sourceFacts(t *testing.T, name string, data []byte) (sharedSourceResult, *ImpactIndex) {
	t.Helper()
	builder, err := NewBuilder(context.Background(), BuildOptions{Files: map[string][]byte{name: data},
		Kinds: []Kind{Contains, Calls}, MaxFiles: 10, MaxDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.Add(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	index := NewImpactIndex()
	return projectSources(builder.sourceGraph, index, builder.enabled)[name], index
}
