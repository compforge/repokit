package analysis

import (
	"context"
	"os/exec"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git"
)

func graphFixture(t *testing.T, files map[string]string, opts cg.Options) *GraphSnapshot {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	snap := CapturedSnapshot{Report: SnapshotReport{Checkout: root, Snapshot: "fixture"}, Contents: git.Snapshot{Files: map[string][]byte{}}}
	for name, body := range files {
		snap.Contents.Files[name] = []byte(body)
	}
	graph, err := snap.Graph(context.Background(), len(files), opts)
	if err != nil {
		t.Fatal(err)
	}
	return graph
}

// +case:id=component_graph,expect=The repository root can also be a component. Nested roots never inherit each other's edges.
func TestComponentDependencyEvidence(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"go.mod":            "module example.org/app\ngo 1.23\nrequire example.org/lib v1.0.0\n",
		"Makefile":          "build: lib/input.txt\n",
		"lib/input.txt":     "data",
		"lib/go.mod":        "module example.org/lib\ngo 1.23\n",
		"lib/unused/go.mod": "module example.org/unused\ngo 1.23\n",
		"lib/main.ts":       "export function target(){return 1}",
		"client/start.ts":   "import {target} from '../lib/main'; export function run(){ return target() }",
		"client/other.ts":   "import {run} from './start'; export function other(){return run()}",
	}, cg.Options{})
	if len(graph.Components) != 3 || len(graph.ComponentDependencies) != 3 || len(graph.DocumentDependencies) < 2 || len(graph.DirectoryDependencies) != 1 {
		t.Fatalf("roots %v dependencies %+v files %v dirs %v gaps %v", graph.Components, graph.ComponentDependencies, graph.DocumentDependencies, graph.DirectoryDependencies, graph.Diagnostics)
	}
	for i, kind := range []string{"build", "manifest", "source"} {
		edge := graph.ComponentDependencies[i]
		if edge.Kind != kind || edge.Source != "." || edge.Target != "lib" || len(edge.Evidence) != 1 {
			t.Fatalf("edge %+v", edge)
		}
		if kind == "source" && len(edge.Evidence[0].SourceRelationIDs) == 0 {
			t.Fatal("lost original relations")
		}
	}
}

func TestWorkspaceDependenciesAndUnownedFiles(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"client/package.json":   `{"name":"client","dependencies":{"api":"workspace:*","external":"1.0.0"}}`,
		"service/package.json":  `{"name":"api"}`,
		"external/package.json": `{"name":"external"}`,
		"unowned.ts":            "export const x=1",
	}, cg.Options{})
	if graph.Owner("unowned.ts") != nil || len(graph.ComponentDependencies) != 1 || graph.ComponentDependencies[0].Target != "service" {
		t.Fatalf("deps: %+v, gaps: %v", graph.ComponentDependencies, graph.Diagnostics)
	}
}

// +case:id=component_query_budget,expect=Keep captured facts and report a missing projection without publishing partial edges.
func TestProjectionBudget(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"a.ts": "import {b} from './b'; export function a(){return b()}",
		"b.ts": "import {c} from './c'; export function b(){return c()}",
		"c.ts": "export function c(){return 1}",
	}, cg.Options{MaxResultRows: 1})
	if len(graph.DocumentDependencies) != 0 || len(graph.Nodes) == 0 {
		t.Fatalf("partial query: %+v", graph.DocumentDependencies)
	}
	for _, d := range graph.Diagnostics {
		if d.Code == "dependency_query_budget" && d.Subject == cg.RelationsSubject {
			return
		}
	}
	t.Fatalf("missing projection diagnostic: %+v", graph.Diagnostics)
}
