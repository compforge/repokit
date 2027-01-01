package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go"
)

func codeComponentsFixture(t *testing.T) string {
	t.Helper()
	root := fixture(t)
	for _, dir := range []string{"lib", "app", "app/nested"} {
		put(t, root, dir+"/package.json", "{}")
	}
	put(t, root, "lib/api.ts", "export function save() {}\nexport class Base {}\n")
	put(t, root, "app/run.ts", "import {save, Base} from '../lib/api';\nexport function run(){ save() }\nexport class Child extends Base {}\n")
	put(t, root, "app/nested/run.ts", "import {save, Base} from '../../lib/api';\nexport function other(){ save() }\nexport class Other extends Base {}\n")
	return root
}

// +case=The same caller, callee and type relationship is visible only when both owners are selected.
// +link=repo://docs/code.md
func TestCodeComponents(t *testing.T) {
	root, home := codeComponentsFixture(t), t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"code", "dead", "--repo", root, "--home", home, "--component="}, nil, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "--component requires") {
		t.Fatalf("empty scope: %s %s", &stdout, &stderr)
	}
	var callers repokit.CallersReport
	codeQuery(t, root, home, &callers, "callers", "--at", "lib/api.ts:1:17", "--component", "lib")
	if len(callers.Callers) != 0 {
		t.Fatalf("outside caller: %v", callers.Callers)
	}
	codeQuery(t, root, home, &callers, "--component", "app", "callers", "--at", "lib/api.ts:1:17", "--component", "lib", "--component", "app")
	if len(callers.Callers) != 1 || callers.Callers[0].Caller.Name != "run" {
		t.Fatalf("callers: %v", callers.Callers)
	}
	var callees repokit.CalleesReport
	codeQuery(t, root, home, &callees, "callees", "--at", "app/run.ts:2:17", "--component", "app")
	if len(callees.Callees) != 0 {
		t.Fatalf("outside callee: %v", callees.Callees)
	}
	codeQuery(t, root, home, &callees, "callees", "--at", "app/run.ts:2:17", "--component", "lib,app")
	if len(callees.Callees) != 1 || callees.Callees[0].Callee.Name != "save" {
		t.Fatalf("callees: %v", callees.Callees)
	}
	var hierarchy repokit.HierarchyReport
	codeQuery(t, root, home, &hierarchy, "hierarchy", "--at", "lib/api.ts:2:14", "--component", "app,lib")
	if len(hierarchy.Children) != 1 || hierarchy.Children[0].Type.Name != "Child" {
		t.Fatalf("children: %v", hierarchy.Children)
	}
	var outline repokit.OutlineReport
	codeQuery(t, root, home, &outline, "outline", "--file", "app/run.ts", "--component", "app")
	if len(outline.Entries) == 0 || outline.Path != "app/run.ts" {
		t.Fatal(outline)
	}
	for _, args := range [][]string{
		{"outline", "--file", "app/nested/run.ts"},
		{"outline", "--at", "app/nested/run.ts:3:14"},
		{"hierarchy", "--at", "lib/api.ts:2:14"},
		{"callees", "--at", "app/nested/run.ts:2:17"},
		{"callers", "--at", "lib/api.ts:1:17"},
		{"dead", "--file", "app/nested/run.ts"},
		{"outline", "--file", "app/run.ts", "--component", "missing"},
	} {
		var out, stderr bytes.Buffer
		argv := append([]string{"code", "--repo", root, "--home", home, "--component", "app"}, args...)
		want := "outside selected Components"
		if slices.Contains(args, "missing") {
			want = "unknown Component"
		}
		if exit := Execute(t.Context(), argv, nil, &out, &stderr); exit != 1 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%v: exit=%d out=%s err=%s", args, exit, &out, &stderr)
		}
	}
}

// +case=File filtering keeps uses within the selected components. Diff evidence obeys ownership on both revisions.
// +link=repo://docs/code/dead.md
func TestDeadComponents(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	for _, dir := range []string{"lib", "app", "app/nested"} {
		put(t, root, dir+"/Makefile", "")
	}
	put(t, root, "lib/api.py", "def save(): pass\n")
	put(t, root, "app/run.py", "from lib.api import save\ndef run(): save()\n")
	put(t, root, "app/nested/run.py", "from lib.api import save\ndef other(): save()\n")
	run := func(args ...string) repokit.DeadcodeReport {
		t.Helper()
		var report repokit.DeadcodeReport
		codeQuery(t, root, home, &report, append([]string{"dead", "--component", "lib"}, args...)...)
		return report
	}
	one := run()
	if one.Scope.Kind != "components" || one.Documents != 2 || !slices.ContainsFunc(one.Nodes, func(n repokit.DeadcodeCandidate) bool {
		return n.Name == "save" && slices.Contains(n.Risks, "component_scope")
	}) {
		t.Fatalf("scope=%+v docs=%d candidates=%v", one.Scope, one.Documents, one.Nodes)
	}
	both := run("--component", "app,lib", "--file", "lib/api.py")
	if !slices.Equal(both.Scope.Components, []string{"app", "lib"}) || both.Documents != 4 || len(both.Nodes) != 0 {
		t.Fatalf("scope=%+v docs=%d candidates=%v", both.Scope, both.Documents, both.Nodes)
	}
	gitCommand(t, root, "add", ".")
	gitCommand(t, root, "commit", "-qm", "components")
	put(t, root, "app/run.py", "def run(): pass\n")
	put(t, root, "app/nested/new.py", "def unused(): pass\n")
	// New paths belong only to the new nested owner, even if the parent previously owned this directory.
	put(t, root, "app/new/Makefile", "")
	put(t, root, "app/new/service.py", "def start(): pass\n")
	diff := run("--base", "HEAD", "--component", "app", "--file", "lib/api.py")
	if diff.Baseline == nil || diff.Baseline.Documents != 4 || diff.Documents != 4 || !slices.Equal(diff.Scope.ChangedFiles, []string{"app/run.py"}) || !slices.ContainsFunc(diff.Nodes, func(n repokit.DeadcodeCandidate) bool { return n.Name == "save" && n.Change == "became_dead" }) {
		t.Fatalf("scope=%+v candidates=%v", diff.Scope, diff.Nodes)
	}
}
