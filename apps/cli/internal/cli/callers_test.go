package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go"
)

// +case=Lookup failures retain file-specific coverage evidence without reporting zero callers for an unresolved target.
func TestCallersLookupFailureDiagnostics(t *testing.T) {
	root := fixture(t)
	home := t.TempDir()
	put(t, root, "large.go", "package demo\nfunc Target() {}\n//"+strings.Repeat("x", 2<<20))
	for _, tc := range []struct{ at, reason string }{
		{"large.go:2:6", "byte limit"},
		{"source file.ts:1:1", "no callable declaration name"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := Execute(context.Background(), []string{"code", "callers", "--at", tc.at, "--json", "--repo", root, "--home", home}, nil, &out, &stderr)
			var result commandResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatalf("invalid result: %v, stderr=%s", err, &stderr)
			}
			if code != 1 || result.Outcome != "failed" || result.Error == nil || !strings.Contains(result.Error.Message, tc.reason) || strings.Contains(result.Summary, "0 static call") {
				t.Fatalf("unexpected lookup result: %s", &out)
			}
			if !slices.ContainsFunc(result.Diagnostics, func(d diagnostic) bool {
				return d.Path == "large.go" && d.Code == "document_byte_limit" && d.Evidence != ""
			}) {
				t.Fatalf("missing file budget diagnostic: %s", &out)
			}
		})
	}
}

// +case=Symbol commands expose the same declaration positions and report coverage through the normal CLI entry point.
func TestSymbolNavigationCLI(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "nav.ts", "class Base {}\nclass Mid extends Base {}\nclass Leaf extends Mid {}\nfunction run() { work(); }\nfunction work() {}\n")
	for _, tc := range []struct {
		args   []string
		code   int
		want   []string
		absent string
	}{
		{[]string{"hierarchy", "--at", "nav.ts:2:7"}, 0, []string{"extends Base (nav.ts:1:7)", "extended by Leaf (nav.ts:3:7)"}, ""},
		{[]string{"hierarchy", "--at", "nav.ts:2:7", "--direction", "children"}, 0, []string{"extended by Leaf"}, "Parents"},
		{[]string{"hierarchy", "--at", "nav.ts:2:7", "--direction", "parents"}, 0, []string{"extends Base"}, "Children"},
		{[]string{"hierarchy", "--at", "nav.ts:2:7", "--direction", "invalid"}, 2, []string{"direction"}, ""},
		{[]string{"callees", "--at", "nav.ts:4:10"}, 0, []string{"nav.ts:4:", "work (nav.ts:5:10)"}, ""},
		{[]string{"callees", "--at", "nav.ts:2:7", "--json"}, 1, []string{"code.callees_failed"}, ""},
	} {
		var out, stderr bytes.Buffer
		args := append([]string{"code"}, tc.args...)
		args = append(args, "--repo", root, "--home", home)
		code := Execute(context.Background(), args, nil, &out, &stderr)
		text := out.String() + stderr.String()
		if code != tc.code {
			t.Fatalf("%v: exit %d: %s", tc.args, code, text)
		}
		for _, part := range tc.want {
			if !strings.Contains(text, part) {
				t.Errorf("%v missing %q: %s", tc.args, part, text)
			}
		}
		if tc.absent != "" && strings.Contains(text, tc.absent) {
			t.Errorf("%v contained %q: %s", tc.args, tc.absent, text)
		}
	}
}

// +case=A skipped module, an unknown call and a missing import retain separate evidence in one lookup.
// +link=repo://docs/code.md
func TestCallAnalysisRemarks(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	gitCommand(t, root, "init", "-q", "-b", "main")
	put(t, root, "store.ts", "export function save() {}")
	put(t, root, "main.ts", `import { save } from "./store";
import { send } from "./absent";
export function run() { helper(); unknownFn() }
export function helper() {}
export function persist() { save(); }
export function notify() { send(); }
`)
	var result struct {
		Diagnostics []diagnostic          `json:"diagnostics"`
		Data        repokit.CalleesReport `json:"data"`
	}
	args := []string{"code", "callees", "--at", "main.ts:3:17", "--repo", root, "--home", home}
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := Execute(t.Context(), args, nil, &out, &stderr); code != 0 {
			t.Fatalf("exit %d: %s %s", code, &out, &stderr)
		}
		return out.String()
	}
	if err := json.Unmarshal([]byte(run(append(args, "--json")...)), &result); err != nil {
		t.Fatal(err)
	}
	r := result.Data
	if len(r.Callees) != 1 || r.Callees[0].Callee.Name != "helper" || r.Remarks.Passed == 0 || r.Snapshot.ReadCount != 1 {
		t.Fatalf("calls=%v passed=%d reads=%d", r.Callees, r.Remarks.Passed, r.Snapshot.ReadCount)
	}
	if len(r.Remarks.Missed) != 1 || r.Remarks.Missed[0].Message != "unknownFn" || !slices.ContainsFunc(r.Remarks.Analysis, func(d cg.Diagnostic) bool {
		return d.Code == "unresolved_import" && d.DeferredImport == "./store"
	}) {
		t.Fatalf("remarks=%+v", r.Remarks)
	}
	if len(result.Diagnostics) != len(r.Diagnostics) || !slices.ContainsFunc(r.Diagnostics, func(d cg.Diagnostic) bool {
		return d.Code == "unresolved_import" && d.Message == "./absent"
	}) {
		t.Fatalf("warnings=%+v diagnostics=%+v", result.Diagnostics, r.Diagnostics)
	}
	for i, d := range result.Diagnostics {
		if d.Severity != "warning" || d.Evidence != fmt.Sprintf("/data/diagnostics/%d", i) || d.Code != r.Diagnostics[i].Code || r.Diagnostics[i].DeferredImport != "" || d.Message == "unknownFn" {
			t.Fatalf("unexpected warning %+v", d)
		}
	}
	if c := r.Coverage; c == nil || c.Goal != cganalysis.Callees || c.Status != cganalysis.Complete || c.Level != cganalysis.O2 || c.Documents != 1 || c.Missed != 1 || c.DeferredImports != 1 {
		t.Fatalf("callee coverage: %+v", c)
	}
	if text := run(args...); !strings.Contains(text, "1 unresolved call(s) in the selected declaration") || !strings.Contains(text, "1 deferred import(s)") || strings.Contains(text, "./store") {
		t.Fatalf("coverage: %s", text)
	}
	var callers repokit.CallersReport
	codeQuery(t, root, home, &callers, "callers", "--at", "main.ts:4:17")
	if c := callers.Coverage; c == nil || c.Goal != cganalysis.Callers || c.Missed != 1 || c.Status != cganalysis.Complete {
		t.Fatalf("caller coverage: %+v", c)
	}
	if len(callers.Callers) != 1 || callers.Remarks.Passed == 0 || len(callers.Remarks.Missed) != 1 || callers.Remarks.Missed[0].Message != "unknownFn" {
		t.Fatalf("callers=%v remarks=%+v", callers.Callers, callers.Remarks)
	}
}

// +case=Unresolved calls in a sibling declaration only affect reverse lookup.
// +link=repo://docs/code.md
func TestCallCoverageDirection(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "entry.ts", "export function ready(){}\nexport function other(){ unknownFn() }")
	for _, goal := range []string{"callers", "callees"} {
		var out, stderr bytes.Buffer
		args := []string{"code", goal, "--at", "entry.ts:1:17", "--repo", root, "--home", home}
		if code := Execute(t.Context(), args, nil, &out, &stderr); code != 0 {
			t.Fatal(code, out.String(), stderr.String())
		}
		if strings.Contains(out.String(), "unresolved call") != (goal == "callers") {
			t.Fatalf("%s: %s", goal, out.String())
		}
	}
}
