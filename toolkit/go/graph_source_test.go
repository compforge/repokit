package repokit_test

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

type memoryGraphSource struct {
	files       map[string]string
	catalog     []repokit.SourceFile
	reads       map[string]int
	directories []string
}

func (s *memoryGraphSource) SnapshotID() string { return "captured-input" }
func (s *memoryGraphSource) ReadDirectory(ctx context.Context, name string) (repokit.SourceDirectory, error) {
	s.directories = append(s.directories, name)
	tree, err := repokit.NewSourceTree(s.catalog)
	if err != nil {
		return repokit.SourceDirectory{}, err
	}
	return tree.ReadDirectory(ctx, name)
}
func (s *memoryGraphSource) ReadSource(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.reads[name]++
	if data, ok := s.files[name]; ok {
		return data, nil
	}
	return "", fs.ErrNotExist
}
func graphMemory(files map[string]string) *memoryGraphSource {
	s := &memoryGraphSource{files: files, reads: map[string]int{}}
	for name, data := range files {
		s.catalog = append(s.catalog, repokit.SourceFile{Path: name, Size: int64(len(data))})
	}
	return s
}
func sourceGraphOptions() repokit.GraphOptions {
	return repokit.GraphOptions{CodeGraph: cg.Options{MaxDocuments: 10, MaxDocumentBytes: 4096, MaxSourceBytes: 16384}, Select: func(name string, _ []cg.Tag) bool { return repokit.IsSourceMaterial(name) }}
}

// +case:id=source_graph_materials,desc=`Captured ignore rules, module declarations and priority share one view`,expect=`Cross-module bindings use CodeGraph facts and omitted materials remain unread with diagnostics`
func TestGraphFromSourceKeepsModulesPriorityAndIgnoreRules(t *testing.T) {
	source := graphMemory(map[string]string{
		"go.mod":                        "module example.org/app\n",
		"lib/go.mod":                    "module example.org/lib\n",
		"zz_changed.go":                 "package main\nimport (\"example.org/lib\"; sdk \"example.org/sdk\"; \"fmt\")\nfunc main(){ lib.Work(); sdk.Run(); fmt.Println() }\n",
		"vendor/example.org/sdk/go.mod": "module example.org/sdk\n",
		"vendor/example.org/sdk/run.go": "package sdk\nfunc Run() {}\n",
		"lib/work.go":                   "package lib\nfunc Work(){}\n",
		"aaa.go":                        "package main\nfunc Background(){}\n",
		"ignored.go":                    "package main\nfunc Ignored(){}\n",
		".gitignore":                    "ignored.go\n",
	})
	// The default boundary must prune the directory before even reading its rules.
	source.catalog = append(source.catalog, repokit.SourceFile{Path: "vendor/.gitignore", Size: -1})
	original := slices.Clone(source.catalog)
	opts := sourceGraphOptions()
	opts.CodeGraph.MaxDocuments = 4
	opts.Prioritize = []string{"zz_changed.go", "lib/work.go"}
	result, err := repokit.GraphFromSource(context.Background(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.Graph.Snapshot() != source.SnapshotID() || result.Documents != 4 {
		t.Fatalf("result: %+v", result)
	}
	for _, name := range []string{"go.mod", "lib/go.mod", "zz_changed.go", "lib/work.go"} {
		if _, ok := result.Sources[name]; !ok {
			t.Errorf("missing %s", name)
		}
	}
	if source.reads["ignored.go"] != 0 || source.reads["aaa.go"] != 0 {
		t.Fatal("omitted sources read", source.reads)
	}
	if !reflect.DeepEqual(source.catalog, original) {
		t.Fatal("input catalog mutated")
	}
	if slices.Contains(source.directories, "vendor") || source.reads["vendor/example.org/sdk/run.go"] != 0 {
		t.Fatalf("external source was visited: directories=%v reads=%v", source.directories, source.reads)
	}
	imports := map[string]cg.Node{}
	for _, node := range result.Graph.Nodes() {
		if node.Kind == cg.Import && node.Location != nil && node.Location.Path == "zz_changed.go" && node.Binding != nil {
			imports[node.Binding.Specifier] = node
		}
	}
	ext := imports["example.org/sdk"]
	if ext.Location == nil || ext.Location.Line != 2 || ext.Binding.LocalName != "sdk" || imports["fmt"].Location == nil {
		t.Fatalf("missing external import facts: %+v", imports)
	}
	modules := map[string]bool{}
	call := false
	for _, node := range result.Graph.Nodes() {
		if node.Kind == cg.Module {
			modules[node.Name] = true
		}
	}
	for _, edge := range result.Graph.Relations() {
		if edge.Kind == cg.Calls {
			target, _ := result.Graph.Node(edge.Target)
			if target.Name == "Work" {
				call = true
			}
		}
	}
	if !modules["example.org/app"] || !modules["example.org/lib"] || !call {
		t.Fatalf("module/binding facts lost: %v calls=%v", modules, call)
	}
	if len(result.InputDiagnostics) != 1 || result.InputDiagnostics[0].Code != "document_limit" {
		t.Fatalf("coverage: %+v", result.InputDiagnostics)
	}
}

// +case:id=source_graph_flow_budget,desc=`Narrow a cross-file receiver through a const guard`,expect=`Resolve the method with defaults and honor a smaller explicit flow budget`
// +link=repo://docs/codegraph.md
func TestGraphFromSourceFlowBudget(t *testing.T) {
	source := graphMemory(map[string]string{
		"model.ts": `export class Ready { kind: "ready" = "ready"; save() {} }
export type Job = Ready | { kind: "waiting" }`,
		"run.ts": `import type { Job } from "./model"
export function run(job: Job) {
	const ready = job.kind === "ready"
	if (ready) job.save()
}`,
	})
	opts := sourceGraphOptions()
	result, err := repokit.GraphFromSource(t.Context(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	found := slices.ContainsFunc(result.Graph.Relations(), func(r cg.Relation) bool {
		if r.Kind != cg.Calls || r.Location.Path != "run.ts" {
			return false
		}
		target, ok := result.Graph.Node(r.Target)
		return ok && target.Location.Path == "model.ts" && target.QualifiedName == "Ready.save"
	})
	if !found || result.Report.Analysis.FlowSteps <= 1 {
		t.Fatalf("call found=%v, flow steps=%d", found, result.Report.Analysis.FlowSteps)
	}

	opts.CodeGraph.Resources.Analysis.FlowSteps = 1
	if _, err := repokit.GraphFromSource(t.Context(), source, opts); !errors.Is(err, cg.ErrBuildBudget) {
		t.Fatalf("explicit flow budget lost: %v", err)
	}
}

func TestGraphFromSourceBudgetReductionIsExplicit(t *testing.T) {
	source := graphMemory(map[string]string{"first.go": "package p\nfunc First(){}\n"})
	opts := sourceGraphOptions()
	one, err := repokit.GraphFromSource(context.Background(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	limit := len(one.Graph.Nodes())
	source = graphMemory(map[string]string{"first.go": "package p\nfunc First(){}\n", "second.go": "package p\nfunc Second(){}\n"})
	opts.CodeGraph.Resources.MaxNodes = limit
	opts.Prioritize = []string{"second.go"}
	if _, err := repokit.GraphFromSource(context.Background(), source, opts); !errors.Is(err, cg.ErrBuildBudget) {
		t.Fatalf("strict budget lost: %v", err)
	}
	opts.RetryOnBudget = true
	result, err := repokit.GraphFromSource(context.Background(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.Documents != 1 || len(result.InputDiagnostics) != 1 || result.InputDiagnostics[0].Code != "graph_budget" {
		t.Fatalf("coverage: %+v", result)
	}
	if _, ok := result.Sources["second.go"]; !ok {
		t.Fatal("priority lost")
	}
	if _, ok := result.Sources["first.go"]; ok {
		t.Fatal("omitted bytes presented as graph source")
	}
}

func TestGraphFromSourceReportsUnavailableInputsAndCancellation(t *testing.T) {
	source := graphMemory(map[string]string{"ok.go": "package p\nfunc OK(){}\n"})
	source.catalog = append(source.catalog, repokit.SourceFile{Path: "missing.go", Size: 1}, repokit.SourceFile{Path: "large.go", Size: 5000})
	result, err := repokit.GraphFromSource(context.Background(), source, sourceGraphOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.InputDiagnostics) != 2 || source.reads["large.go"] != 0 {
		t.Fatalf("coverage=%+v reads=%v", result.InputDiagnostics, source.reads)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := repokit.GraphFromSource(ctx, source, sourceGraphOptions()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	source.catalog = []repokit.SourceFile{{Path: "../.gitignore", Size: 1}}
	if _, err := repokit.GraphFromSource(context.Background(), source, sourceGraphOptions()); err == nil {
		t.Fatal("invalid path accepted")
	}
}

// +case:id=go_role_facts,desc=`Runtime main and init declarations can live outside main.go`,expect=`Roles use semantic entrypoint facts and reject filename-only guesses`
func TestSourceRolesConsumeGoEntrypointFacts(t *testing.T) {
	graph, _, err := cg.Analyze(context.Background(), "roles", []cg.Document{
		{Path: "cmd/run.go", Content: []byte("package main\nfunc main(){}\n")},
		{Path: "lib/main.go", Content: []byte("package lib\nfunc Helper(){}\n")},
		{Path: "lib/setup.go", Content: []byte("package lib\nfunc init(){}\n")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		entry bool
	}{{"cmd/run.go", true}, {"lib/main.go", false}, {"lib/setup.go", true}} {
		roles := repokit.SourceRoles(tc.name, graph)
		if !slices.Contains(roles, "source") || slices.Contains(roles, "entrypoint") != tc.entry {
			t.Errorf("%s: %v", tc.name, roles)
		}
	}
	if slices.Contains(repokit.SourceRoles("cmd/run.go", nil), "entrypoint") {
		t.Fatal("invented runtime entrypoint without graph")
	}
}

func TestSourceRolesPreserveRepositoryConventions(t *testing.T) {
	for _, tc := range []struct{ name, role string }{{"go.work", "manifest"}, {"go.work.sum", "lock"}, {"test_app.py", "test"}, {"conftest.py", "test"}, {"__main__.py", "entrypoint"}, {"web/main.ts", "entrypoint"}, {"src/__tests__/a.js", "test"}, {"tsconfig.build.json", "manifest"}} {
		if roles := repokit.SourceRoles(tc.name, nil); !slices.Contains(roles, tc.role) {
			t.Errorf("%s: %v", tc.name, roles)
		}
	}
	for _, name := range []string{"vendor/a.go", ".venv/lib/a.py", "node_modules/a.js", "testdata/a.go"} {
		if !repokit.IsSourceMaterial(name) {
			t.Errorf("source format lost for %s", name)
		}
	}
	source := graphMemory(map[string]string{"main.py": "from fastapi import FastAPI\napp=FastAPI()\n@app.get('/x')\ndef get_x(): return 1\n"})
	result, err := repokit.GraphFromSource(context.Background(), source, sourceGraphOptions())
	if err != nil {
		t.Fatal(err)
	}
	roles := repokit.SourceRoles("main.py", result.Graph)
	if !slices.Contains(roles, "handler") || !slices.Contains(roles, "entrypoint") {
		t.Fatal(roles)
	}
}

func TestOpenGraphSourceRetainsPinnedBytesAndObservesLiveDirectory(t *testing.T) {
	ctx := context.Background()
	root := fixture(t)
	pinned, err := repokit.OpenGraphSource(ctx, repokit.InputRequest{Repository: root, Head: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := pinned.ReadSource(ctx, "main.go")
	if err != nil {
		t.Fatal(err)
	}
	changed := "package main\nfunc main() { println(1) }\n"
	put(t, root, "main.go", changed)
	after, err := pinned.ReadSource(ctx, "main.go")
	if err != nil || after != before {
		t.Fatalf("pinned source changed: %q %v", after, err)
	}
	git(t, root, "add", "main.go")
	staged, err := repokit.OpenGraphSource(ctx, repokit.InputRequest{Repository: root, Staged: true})
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, "main.go", "package main\nfunc main() {}\n")
	data, err := staged.ReadSource(ctx, "main.go")
	if err != nil || data != changed || staged.SnapshotID() == pinned.SnapshotID() {
		t.Fatalf("staged identity/bytes lost: %q %v", data, err)
	}

	// Unpacked source has no Git requirement and carries no immutable identity.
	directory := t.TempDir()
	live, err := repokit.OpenGraphSource(ctx, repokit.InputRequest{Repository: directory})
	if err != nil {
		t.Fatal(err)
	}
	put(t, directory, "main.go", changed)
	entries, err := live.ReadDirectory(ctx, ".")
	files := entries.Documents
	if err != nil || len(files) != 1 || files[0].Path != "main.go" {
		t.Fatalf("live catalog: %+v %v", files, err)
	}
	data, err = live.ReadSource(ctx, "main.go")
	if err != nil || data != changed || live.SnapshotID() != "working-directory" {
		t.Fatalf("live view: %q %v", data, err)
	}
}

// +case:id=package_entry_scope,expect=`Explicit empty resolutions win per occurrence and ambiguous or omitted targets never become calls`
func TestGraphFromSourcePackageEntryScope(t *testing.T) {
	const source = "import {work} from 'lib/sub'; export function run(){return work()}"
	const entry = `{"name":"lib","exports":{"./sub":"./work.js"}}`
	files := map[string]string{
		"caller.ts": source, "other.ts": source,
		"lib/package.json": entry,
		"lib/work.ts":      "export function work(){}",
	}
	opts := sourceGraphOptions()
	opts.Select = nil
	extractor, err := cg.NewExtractor(cg.ExtractionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := extractor.Extract(t.Context(), cg.Document{Path: "caller.ts", Content: []byte(source)})
	if err != nil || len(facts.Imports) != 1 {
		t.Fatalf("extract import: %v %+v", err, facts.Imports)
	}
	opts.CodeGraph.Imports = []cg.ImportResolution{{Document: "caller.ts", Import: facts.Imports[0], Confidence: cg.Exact}}
	check := func(want ...string) {
		t.Helper()
		input := graphMemory(files)
		result, err := repokit.GraphFromSource(t.Context(), input, opts)
		if err != nil {
			t.Fatal(err)
		}
		var callers []string
		for _, edge := range result.Graph.Relations() {
			if edge.Kind == cg.Calls {
				node, _ := result.Graph.Node(edge.Source)
				callers = append(callers, node.Location.Path)
			}
		}
		if !slices.Equal(callers, want) {
			t.Fatalf("want caller %q, got %v, diagnostics %v", want, callers, result.Report.Diagnostics)
		}
		for name, n := range input.reads {
			if n > 1 {
				t.Fatalf("reread %s %d times", name, n)
			}
		}
	}
	check("other.ts")
	files["duplicate/package.json"] = entry
	check()
	delete(files, "duplicate/package.json")
	files["lib/package.json"] = `{"name":"lib","exports":{"./sub":{"import":"./work.js","require":"./other.js"}}}`
	check()
	files["lib/package.json"] = `{"name":"lib","exports":{"./sub":null}}`
	files["lib/index.ts"] = "export function work(){}"
	check()
	files["lib/package.json"] = entry
	opts.Prioritize = []string{"caller.ts", "other.ts"}
	opts.CodeGraph.MaxDocuments = 3
	check()
}

// +case:id=output_mapping_admission,expect=`A captured TypeScript output layout binds imports only when selected for this build`
func TestGraphFromSourceOutputMapping(t *testing.T) {
	files := map[string]string{
		"tests/run.mjs": "import {work} from '../dist/work.js'; export function run(){return work()}",
		"src/work.ts":   "export function work(){}",
		"tsconfig.json": `{"compilerOptions":{"rootDir":"src","outDir":"dist"}}`,
	}
	opts := sourceGraphOptions()
	for _, admit := range []bool{false, true} {
		opts.Select = func(name string, _ []cg.Tag) bool { return name != "tsconfig.json" || admit }
		result, err := repokit.GraphFromSource(t.Context(), graphMemory(files), opts)
		if err != nil {
			t.Fatal(err)
		}
		run := result.Graph.Find("tests/run.mjs", cg.Function, "run")[0]
		calls := result.Graph.RelationsFrom(run.ID, cg.Calls)
		if !admit && len(calls) != 0 {
			t.Fatalf("omitted config selected target: %+v", calls)
		}
		if admit && (len(calls) != 1 || calls[0].Confidence != cg.Constrained || calls[0].Target != result.Graph.Find("src/work.ts", cg.Function, "work")[0].ID) {
			t.Fatalf("output binding: %+v", calls)
		}
	}
}

// +case=TypeScript host declarations are confined to the admitted snapshot and the configured root.
// +link=repo://docs/codegraph.md#typescript-声明环境
func TestGraphFromSourceDeclarationEnvironment(t *testing.T) {
	const summary = ".codegraph/typescript.json"
	const src = "export function main() { return runtime.label.trim() }"
	files := map[string]string{
		summary:       `{"root":"app","globals":{"runtime":{"value":"host"}},"types":{"host":{"properties":{"label":"string"}}}}`,
		"app/main.ts": src, "elsewhere/main.ts": src,
	}
	build := func(opts repokit.GraphOptions, wantInside bool) {
		t.Helper()
		source := graphMemory(files)
		result, err := repokit.GraphFromSource(t.Context(), source, opts)
		if err != nil {
			t.Fatal(err)
		}
		gaps := map[string]bool{}
		for _, d := range result.Report.Gaps() {
			if d.Message == "runtime" || d.Message == "label" || d.Message == "trim" {
				gaps[d.Location.Path] = true
			}
		}
		if gaps["app/main.ts"] != wantInside || !gaps["elsewhere/main.ts"] || source.reads[summary] > 1 {
			t.Fatalf("reads=%v, gaps=%+v", source.reads, result.Report.Gaps())
		}
	}
	opts := sourceGraphOptions()
	build(opts, false)
	opts.CodeGraph.Scope = []string{"app", "elsewhere"}
	build(opts, true)
	opts = sourceGraphOptions()
	opts.Select = func(name string, _ []cg.Tag) bool { return name != summary }
	build(opts, true)
	opts = sourceGraphOptions()
	opts.CodeGraph.MaxDocumentBytes = 100
	build(opts, true)
	for _, bad := range []string{"{", "null", `{"globals":{"runtime":{"value":"missing"}}}`} {
		files[summary] = bad
		opts = sourceGraphOptions()
		_, err := repokit.GraphFromSource(t.Context(), graphMemory(files), opts)
		if err == nil || !strings.Contains(err.Error(), summary) {
			t.Fatalf("bad summary: %v", err)
		}
		opts.CodeGraph.Components = []cg.Component{{Root: ".", TypeScriptDeclarations: &cg.TypeScriptDeclarations{}}}
		build(opts, true)
		opts.CodeGraph.Components = []cg.Component{{Root: ".", TypeScriptLibrary: &cg.TypeScriptLibrary{
			Files: map[string]string{"lib/index.d.ts": "export {}"},
		}}}
		build(opts, true)
	}
}

// +case=Project metadata is admitted before lower-priority source files.
func TestGraphFromSourceTypeScriptConfigBudget(t *testing.T) {
	files := map[string]string{"a.ts": "export const a = 0", "src/z.ts": "export const z = 1", "src/tsconfig.json": "{}", ".codegraph/typescript.json": "{}", "src/package.json": "{}"}
	opts := sourceGraphOptions()
	opts.CodeGraph.MaxDocuments = 4
	opts.Prioritize = []string{"src/z.ts"}
	src := graphMemory(files)
	r, err := repokit.GraphFromSource(t.Context(), src, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Sources) != 4 || src.reads["a.ts"] != 0 || len(r.InputDiagnostics) != 1 || r.InputDiagnostics[0].Location.Path != "a.ts" {
		t.Fatalf("reads=%v omissions=%v", src.reads, r.InputDiagnostics)
	}
}

// +case=A supplied manifest path scopes external imports in a sparse graph.
// It cannot create a document or classify a sibling's unresolved import.
// +link=repo://docs/codegraph.md
func TestSparseComponentManifests(t *testing.T) {
	const src = `import {Client} from "sdk"; export function run(c:Client){ c.send() }`
	source := graphMemory(map[string]string{"app/use.ts": src, "application/use.ts": src})
	opts := sourceGraphOptions()
	opts.CodeGraph.Components = []cg.Component{{Root: "app", Manifests: []string{"app/package.json"}}}
	result, err := repokit.GraphFromSource(t.Context(), source, opts)
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, d := range result.Report.Diagnostics {
		if d.Code == "unresolved_import" {
			missing = append(missing, d.Location.Path)
		}
	}
	if !slices.Equal(missing, []string{"application/use.ts"}) || result.Documents != 2 || source.reads["app/package.json"] != 0 {
		t.Fatalf("missing=%v reads=%v report=%+v", missing, source.reads, result.Report.Diagnostics)
	}
}
