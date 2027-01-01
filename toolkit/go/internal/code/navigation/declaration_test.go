package navigation

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
)

// +case=Both directions resolve the same cross-file call without publishing unrelated code.
// +link=repo://docs/code.md
func TestCallGoals(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	const prefix = "/* 文 */ export function "
	for path, source := range map[string]string{
		"app.ts":       "import {save} from './store';\r\n" + prefix + "run(){ save() }\r\n",
		"store.ts":     "export function save() {}\n",
		"unrelated.ts": "export function idle() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	input := analysis.InputRequest{Repository: root}
	run := Position{InputRequest: input, Path: "app.ts", Line: 2, Column: len(prefix) + 1}
	save := Position{InputRequest: input, Path: "store.ts", Line: 1, Column: len("export function ") + 1}
	for _, tc := range []struct {
		name     string
		position Position
		goal     cganalysis.Goal
		target   string
	}{
		{"callees", run, cganalysis.Callees, "run"},
		{"callers", save, cganalysis.Callers, "save"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decl, g, err := Callable(t.Context(), tc.position, tc.goal)
			if err != nil {
				t.Fatal(err)
			}
			if decl.Target.Name != tc.target || decl.Snapshot.Snapshot != g.Snapshot() || !slices.Equal(g.Report().Documents, []string{"app.ts", "store.ts"}) {
				t.Fatalf("target=%q snapshot=%s docs=%v", decl.Target.Name, g.Snapshot(), g.Report().Documents)
			}
			if tc.goal == cganalysis.Callees && (decl.Snapshot.ReadCount != 2 || decl.Snapshot.FileCount != 3 || !decl.Snapshot.Complete) {
				t.Fatalf("unexpected reads: %+v", decl.Snapshot)
			}
			edges := g.RelationsFrom(decl.Target.ID, cg.Calls)
			if tc.goal == cganalysis.Callers {
				edges = g.RelationsTo(decl.Target.ID, cg.Calls)
			}
			if len(edges) != 1 || edges[0].Location.Path != "app.ts" {
				t.Fatalf("calls=%+v", edges)
			}
		})
	}
}

// +case=An invalid coordinate cannot spill into a declaration on a later line.
func TestSymbolRootBounds(t *testing.T) {
	for _, p := range []Position{{Line: 1, Column: 14}, {Line: 3, Column: 1}} {
		if _, err := p.symbolRoot([]byte("//\nfunction run(){}")); err == nil {
			t.Fatalf("accepted %d:%d", p.Line, p.Column)
		}
	}
}
