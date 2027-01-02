package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/compforge/repokit/toolkit/go/errs"
)

func TestViewCommandHelpAndUsage(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"view", "--help"}, nil, &out, &stderr); code != 0 || !strings.Contains(out.String(), "--max-documents") {
		t.Fatal(code, out.String(), stderr.String())
	}
	for _, flags := range [][]string{
		{"--level", "O3"}, {"--workers", "-1"}, {"--json"}, {"--timeout", "0s"}, {"--max-documents", "0"}, {"--addr", "0.0.0.0:5484"}, {"extra"},
		{"--code", "unresolved_import"}, {"--limit", "3"}, {"--category", "unknown"}, {"--diagnostics", "--category", "invalid"},
		{"--diagnostics", "--limit", "-1"}, {"--diagnostics", "--addr", "127.0.0.1:0"},
	} {
		out.Reset()
		stderr.Reset()
		if code := Execute(context.Background(), append([]string{"view"}, flags...), nil, &out, &stderr); code != 2 {
			t.Fatal(flags, code, out.String(), stderr.String())
		}
		if flags[0] == "--json" {
			if stderr.Len() != 0 || string(resultData(t, out.Bytes())) != "null" {
				t.Fatal(&out, &stderr)
			}
		} else if out.Len() != 0 || stderr.Len() == 0 {
			t.Fatal(&out, &stderr)
		}
	}
}

// +case:id=view_diagnostics,expect=`A one-shot report exposes matching locations without hiding other counts or starting the HTTP listener`
func TestViewDiagnostics(t *testing.T) {
	root := fixture(t)
	put(t, root, "consumer.ts", "import {a} from './source file'; import {b} from './missing'; import {c} from './absent'; export function f(){ return a() + b() + c() + unknownFn() }\n")
	run := func(flags ...string) []byte {
		t.Helper()
		var out, stderr bytes.Buffer
		args := append([]string{"view", "--repo", root, "--diagnostics"}, flags...)
		if exit := Execute(t.Context(), args, nil, &out, &stderr); exit != 0 || stderr.Len() != 0 {
			t.Fatalf("exit=%d stdout=%s stderr=%s", exit, out.String(), stderr.String())
		}
		return out.Bytes()
	}
	text := string(run("--code", "unresolved_import", "--limit", "1"))
	for _, want := range []string{"Analysis O1", "documents 5/5", "captureComplete=true", "Cross-file calls: 1", "unresolved_import_binding", "Showing 1 of 2", "consumer.ts:1:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	data := run("--code", "unresolved_import", "--limit", "1", "--json")
	var report viewReport
	if err := json.Unmarshal(resultData(t, data), &report); err != nil {
		t.Fatal(err)
	}
	if report.Coverage.Diagnostics < 2 || report.Coverage.Missed == 0 || report.Analysis.Level != cganalysis.O1 || report.Analysis.Candidates != 5 || report.Documents != 5 || report.CrossFileCalls != 1 || report.DocumentPairs == 0 ||
		report.Counts["unresolved_import"] != 2 || report.Counts["unresolved_import_binding"] == 0 ||
		report.Matched != 2 || len(report.Diagnostics) != 1 ||
		report.Diagnostics[0].Code != "unresolved_import" || report.Diagnostics[0].Location.Path != "consumer.ts" {
		t.Fatalf("report=%+v", report)
	}
	var result commandResult
	if err := json.Unmarshal(data, &result); err != nil || result.Command != "repocli view" || result.Outcome != "succeeded" ||
		len(result.Diagnostics) != 1 || result.Diagnostics[0].Evidence != "/data/diagnostics/0" {
		t.Fatalf("unexpected result %s: %v", data, err)
	}
	data = run("--category", "unknown", "--json")
	result = commandResult{}
	report = viewReport{}
	if err := json.Unmarshal(resultData(t, data), &report); err != nil || len(report.Diagnostics) == 0 || report.Diagnostics[0].Channel != "missed" {
		t.Fatal(err, report)
	}
	if err := json.Unmarshal(data, &result); err != nil || len(result.Diagnostics) != 0 {
		t.Fatalf("missed bindings promoted to warnings: %s", data)
	}
	data = run("--category", "environment", "--code", "unresolved_import", "--limit", "1", "--json")
	report = viewReport{}
	if err := json.Unmarshal(resultData(t, data), &report); err != nil || report.Matched != 2 || len(report.Diagnostics) != 1 || report.Diagnostics[0].Category != cg.DiagnosticEnvironment || report.Categories[cg.DiagnosticEnvironment] < 2 || len(report.Categories) != 6 {
		t.Fatalf("filtered categories %s: %v", data, err)
	}
	data = run("--max-documents", "1", "--code", "unknown", "--json")
	report = viewReport{}
	if err := json.Unmarshal(resultData(t, data), &report); err != nil ||
		report.Analysis.Candidates != 5 || report.Analysis.MaxDocuments != 1 || report.Documents != 1 || report.Counts["document_limit"] == 0 || report.Matched != 0 || report.Diagnostics == nil || len(report.Diagnostics) != 0 {
		t.Fatalf("filtered report %s: %v", data, err)
	}
}

// +case=Depth and coverage remain explicit when local TypeScript discovery is disabled.
func TestViewAnalysisLevels(t *testing.T) {
	root := fixture(t)
	put(t, root, "client.ts", "import {a} from './source file'; export function f(b:boolean){ if(b) return a(); return 0 }")
	for _, tc := range []struct{ level, want string }{{"o0", "Declarations only"}, {"O2", "Cross-file calls: 1"}} {
		var out, stderr bytes.Buffer
		code := Execute(t.Context(), []string{"view", "--repo", root, "--diagnostics", "--typescript-environment", "off", "--level", tc.level, "--workers", "1"}, nil, &out, &stderr)
		if code != 0 || !strings.Contains(out.String(), "Analysis "+strings.ToUpper(tc.level)) || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "FlowSteps") {
			t.Fatal(code, out.String(), stderr.String())
		}
	}
}

func TestViewDiagnosticSampling(t *testing.T) {
	g := &repokit.GraphSnapshot{
		Snapshot: repokit.SnapshotReport{Diagnostics: []repokit.Diagnostic{{Code: "unavailable"}}},
		Remarks: cganalysis.Remarks{Analysis: []cg.Diagnostic{
			{Code: "dynamic_call", Resolution: cg.Resolution{Status: cg.StatusDynamic}},
			{Code: "dynamic_reference", Reason: "dynamic_receiver", Resolution: cg.Resolution{Status: cg.StatusDynamic}},
			{Code: "unresolved_import", ImportFailure: "dynamic_specifier"},
		}, Missed: []cg.Diagnostic{
			{Code: "unresolved_reference", Reason: "receiver_type_unknown"},
			{Code: "unresolved_reference", Reason: "receiver_type_unknown"},
		}},
	}
	r := summarizeView(g, "", "", 0)
	if r.Coverage.Missed != 2 || r.DynamicCalls != 1 || r.Matched != 2 || len(r.Diagnostics) != 2 ||
		r.Reasons["unresolved_reference"]["receiver_type_unknown"] != 2 || len(r.Snapshot.Diagnostics) != 1 {
		t.Fatal(r)
	}
	r = summarizeView(g, "", cg.DiagnosticDynamic, 1)
	if r.Coverage.Missed != 2 || r.Matched != 3 || len(r.Diagnostics) != 1 || r.Categories[cg.DiagnosticDynamic] != 3 {
		t.Fatal(r)
	}
	r = summarizeView(g, "dynamic_reference", "", 0)
	if r.Matched != 1 || len(r.Diagnostics) != 1 || r.Diagnostics[0].Category != cg.DiagnosticDynamic {
		t.Fatal(r)
	}
	r = summarizeView(g, "dynamic_call", "", 1)
	if r.Matched != 1 || len(r.Diagnostics) != 1 ||
		r.Diagnostics[0].Code != "dynamic_call" || r.Counts["unresolved_reference"] != 2 {
		t.Fatal(r)
	}
}

// +case=Filtering for missing evidence includes unresolved callee reads with a dynamic call code.
func TestViewCategoryIncludesCalleeGaps(t *testing.T) {
	g := &repokit.GraphSnapshot{Remarks: cganalysis.Remarks{Missed: []cg.Diagnostic{
		{Code: "dynamic_call", Reason: "receiver_type_unknown", Resolution: cg.Resolution{Status: cg.StatusDynamic}},
	}, Analysis: []cg.Diagnostic{{Code: "dynamic_call", Resolution: cg.Resolution{Status: cg.StatusDynamic}}},
	}}
	r := summarizeView(g, "", "", 0)
	if r.Coverage.Missed != 1 || r.Matched != 1 || len(r.Diagnostics) != 1 || r.Diagnostics[0].Category != cg.DiagnosticUnknown {
		t.Fatal(r)
	}
	r = summarizeView(g, "", cg.DiagnosticUnknown, 0)
	if r.Matched != 1 || len(r.Diagnostics) != 1 || r.Diagnostics[0].Reason != "receiver_type_unknown" || r.DynamicCalls != 2 || r.Categories[cg.DiagnosticDynamic] != 1 || r.Categories[cg.DiagnosticUnknown] != 1 {
		t.Fatal(r)
	}
}

// +case=External declarations explain a fluent assertion without admitting the library or hiding a shadowed receiver.
// +link=repo://docs/view.md
func TestViewTypeScriptEnvironment(t *testing.T) {
	root, lib := fixture(t), t.TempDir()
	put(t, root, "use.ts", `import {expect} from "checks"
import {run} from "./model"
export function test() { expect(run().id).not.equal(1) }
export function unknown(expect:any) { expect(0).not.equal(2) }`)
	put(t, root, "model.ts", "export function run(){ return {id: 1} }")
	put(t, lib, "env.json", `{"declarations":{"modules":{"checks":{"expect":{"value":"?","call":"?"}}}},"project":{"files":{"checks/index.d.ts":"interface Match<T> { not: Match<T>; equal(value:T): void } export declare function expect<T>(actual:T): Match<T>"}}}`)
	query := func(extra ...string) viewReport {
		t.Helper()
		var out, stderr bytes.Buffer
		args := []string{"view", "--diagnostics", "--repo", root, "--code", "dynamic_call", "--limit", "0", "--json"}
		if exit := Execute(t.Context(), append(args, extra...), nil, &out, &stderr); exit != 0 {
			t.Fatalf("exit=%d %s %s", exit, out.String(), stderr.String())
		}
		var report viewReport
		if err := json.Unmarshal(resultData(t, out.Bytes()), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	put(t, root, "package.json", `{"dependencies":{"checks":"1.0.0"}}`)
	put(t, root, ".gitignore", "ignored.ts\nnode_modules/\n")
	put(t, root, "node_modules/checks/package.json", `{"name":"checks","version":"1.0.0"}`)
	put(t, root, "node_modules/checks/index.d.ts", `interface Match<T> { not: Match<T>; equal(value:T): void } export declare function expect<T>(actual:T): Match<T>`)
	before := query("--typescript-environment", "off")
	automatic := query()
	if len(automatic.TypeScript) != 1 || automatic.TypeScript[0].Packages != 1 ||
		automatic.Documents != before.Documents || automatic.Snapshot.Snapshot != before.Snapshot.Snapshot ||
		automatic.CrossFileCalls != 1 || automatic.DynamicCalls >= before.DynamicCalls || automatic.DynamicCalls == 0 {
		t.Fatalf("automatic=%+v before=%+v", automatic, before)
	}
	after := query("--typescript-environment", filepath.Join(lib, "env.json"))
	if after.TypeScript != nil || after.Documents != before.Documents || after.Snapshot.Snapshot != before.Snapshot.Snapshot ||
		after.CrossFileCalls != 1 || before.DynamicCalls <= after.DynamicCalls {
		t.Fatalf("before=%+v after=%+v", before, after)
	}
	for _, d := range after.Diagnostics {
		if d.Location.Path == "use.ts" && d.Location.Line == 3 {
			t.Fatalf("missed external call: %+v", d)
		}
	}
	put(t, root, ".codegraph/typescript.json", `{"globals":{}}`)
	if summary := query(); summary.TypeScript != nil || summary.DynamicCalls != before.DynamicCalls {
		t.Fatalf("summary=%+v", summary)
	}
	if after.DynamicCalls == 0 {
		t.Fatal("lost shadowed receiver")
	}
}

func TestViewRejectsInvalidTypeScriptEnvironment(t *testing.T) {
	root, lib := fixture(t), t.TempDir()
	for _, invalid := range []string{"{", "null", `{"globals":{}}`, `{"declarations":{},"project":{"files":{}}}`} {
		put(t, lib, "env.json", invalid)
		var out, stderr bytes.Buffer
		args := []string{"view", "--diagnostics", "--repo", root, "--typescript-environment", filepath.Join(lib, "env.json")}
		if exit := Execute(t.Context(), args, nil, &out, &stderr); exit == 0 || !strings.Contains(stderr.String(), "env.json") {
			t.Fatalf("exit=%d %s %s", exit, out.String(), stderr.String())
		}
	}
}

// +case=Two components import the same dependency with incompatible result
// types. Each checker must retain only its own invalid call.
// +link=repo://docs/view.md
func TestViewTypeScriptBins(t *testing.T) {
	root := fixture(t)
	put(t, root, ".gitignore", "node_modules/\n")
	for dir, typ := range map[string]string{"web": "string", "tool": "number"} {
		put(t, root, dir+"/package.json", `{"dependencies":{"checks":"*"}}`)
		put(t, root, dir+"/node_modules/checks/package.json", `{"name":"checks"}`)
		put(t, root, dir+"/node_modules/checks/index.d.ts", "export declare function read(): "+typ)
		put(t, root, dir+"/use.ts", `import {read} from "checks"; read().trim(); read().toFixed()`)
	}
	var out, stderr bytes.Buffer
	if exit := Execute(t.Context(), []string{"view", "--diagnostics", "--repo", root, "--json", "--code", "dynamic_call", "--limit", "0"}, nil, &out, &stderr); exit != 0 {
		t.Fatalf("%d %s %s", exit, out.String(), stderr.String())
	}
	var r viewReport
	if err := json.Unmarshal(resultData(t, out.Bytes()), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.TypeScript) != 2 || r.TypeScript[0].Bin != "tool/node_modules" || r.TypeScript[1].Bin != "web/node_modules" {
		t.Fatal(r.TypeScript)
	}
	want := map[string]string{"web/use.ts": "toFixed", "tool/use.ts": "trim"}
	for _, d := range r.Diagnostics {
		if d.Location.Path == "web/use.ts" || d.Location.Path == "tool/use.ts" {
			if d.Message != want[d.Location.Path] {
				t.Errorf("unexpected diagnostic %+v", d)
			}
			delete(want, d.Location.Path)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing diagnostics %v: %+v", want, r.Diagnostics)
	}
}

func TestViewBudgetGuidance(t *testing.T) {
	for _, tc := range []struct {
		level cganalysis.Level
		hint  string
	}{{cganalysis.O2, "--level O1"}, {cganalysis.O1, "--level O0"}, {cganalysis.O0, "--max-documents"}} {
		err := viewBudgetError(tc.level, ".", cg.ErrBuildBudget)
		var problem *errs.Error
		if !errors.Is(err, cg.ErrBuildBudget) || !errors.As(err, &problem) || !strings.Contains(problem.Hint, tc.hint) {
			t.Fatal(err)
		}
	}
}

// +case=Multiple selected roots share a single graph, exclude nested owners and consume a single document budget.
// +link=repo://docs/view.md
func TestViewComponents(t *testing.T) {
	root := fixture(t)
	for _, name := range []string{"app", "app/nested", "lib"} {
		put(t, root, name+"/package.json", "{}")
	}
	put(t, root, "app/start.ts", "import {work} from '../lib/impl'; export function run(){return work()}")
	put(t, root, "app/nested/other.ts", "export function excluded(){}")
	put(t, root, "lib/impl.ts", "export function work(){return 42}")
	run := func(flags ...string) viewReport {
		t.Helper()
		var out, stderr bytes.Buffer
		args := append([]string{"view", "--repo", root, "--diagnostics", "--json", "--max-documents", "4"}, flags...)
		if code := Execute(t.Context(), args, nil, &out, &stderr); code != 0 {
			t.Fatal(code, out.String(), stderr.String())
		}
		var report viewReport
		if err := json.Unmarshal(resultData(t, out.Bytes()), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	both := run("--component", "lib", "--component", "app", "--component", "lib")
	if strings.Join(both.Analysis.Components, ",") != "app,lib" || both.Analysis.Candidates != 4 || both.Documents != 4 || both.CrossFileCalls != 1 || both.Counts["document_limit"] != 0 {
		t.Fatalf("multi-component report: %+v", both)
	}
	one := run("--component", "app")
	if one.Analysis.Candidates != 2 || one.Documents != 2 || one.CrossFileCalls != 0 || one.Snapshot.Snapshot != both.Snapshot.Snapshot {
		t.Fatalf("single-component report: %+v", one)
	}
	var out, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"view", "--diagnostics", "--repo", root, "--component", "app,missing"}, nil, &out, &stderr); code == 0 || !strings.Contains(stderr.String(), "unknown Component") {
		t.Fatal(code, out.String(), stderr.String())
	}
}
