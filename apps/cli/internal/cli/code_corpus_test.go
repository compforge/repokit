package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// The two positions are declaration names. Each site is the location of the call expression.
type corpusCall struct {
	caller, callee string
	sites          []string
}

type corpusOutline struct {
	file                 string
	typeKind             cg.NodeKind
	clock, gauge         string
	clockTick, gaugeTick string
	poll, sample         string
	externalReset        string
}

type corpusHierarchy struct {
	at       string
	parents  []string
	children []string
}

func codeQuery(t *testing.T, root, home string, result any, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	argv := append([]string{"code"}, args...)
	argv = append(argv, "--repo", root, "--home", home, "--json")
	if status := Execute(context.Background(), argv, nil, &stdout, &stderr); status != 0 {
		t.Fatalf("%v: exit %d: %s %s", args, status, &stdout, &stderr)
	}
	if err := json.Unmarshal(resultData(t, stdout.Bytes()), result); err != nil {
		t.Fatal(err)
	}
}

func corpusPosition(t *testing.T, loc *cg.Location) string {
	t.Helper()
	if loc == nil {
		t.Fatal("missing source location")
	}
	return fmt.Sprintf("%s:%d:%d", loc.Path, loc.Line, loc.Column)
}

// +case=Cross-file calls through aliases and calls to typed receivers resolve in both directions, retaining distinct sites and excluding same-named declarations.
func checkCorpusCalls(t *testing.T, root, home string, pair corpusCall) {
	t.Helper()
	for _, command := range []string{"callers", "callees"} {
		t.Run(command, func(t *testing.T) {
			at, endpoint := pair.callee, pair.caller
			if command == "callees" {
				at, endpoint = pair.caller, pair.callee
			}
			var want []string
			for _, site := range pair.sites {
				want = append(want, endpoint+" at "+site)
			}
			checkCorpusCallSites(t, root, home, command, at, want...)
		})
	}
}

func checkCorpusCallSites(t *testing.T, root, home, command, at string, want ...string) {
	t.Helper()
	var got []string
	record := func(node cg.Node, call cg.Relation) {
		if len(call.Evidence) == 0 || !call.Confidence.Valid() {
			t.Fatalf("call lacks binding evidence: %+v", call)
		}
		match := corpusPosition(t, node.NameLocation) + " at " + corpusPosition(t, &call.Location)
		got = append(got, match)
	}
	var target cg.Node
	if command == "callers" {
		var report repokit.CallersReport
		codeQuery(t, root, home, &report, command, "--at", at)
		target = report.Target
		for _, site := range report.Callers {
			record(site.Caller, site.Call)
		}
	} else {
		var report repokit.CalleesReport
		codeQuery(t, root, home, &report, command, "--at", at)
		target = report.Target
		for _, site := range report.Callees {
			record(site.Callee, site.Call)
		}
	}
	if pos := corpusPosition(t, target.NameLocation); pos != at {
		t.Fatalf("resolved %s, want %s", pos, at)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// +case=File and type outlines preserve declaration order and distinguish same-named methods by position. A Go receiver in a different file appears only in its type outline.
func checkCorpusOutline(t *testing.T, root, home string, want corpusOutline) {
	t.Helper()
	var file repokit.OutlineReport
	codeQuery(t, root, home, &file, "outline", "--file", want.file)
	if file.Path != want.file || len(file.Entries) != 4 {
		t.Fatalf("file outline %s: got path %q and %d roots, want four roots", want.file, file.Path, len(file.Entries))
	}
	check := func(entry *repokit.OutlineEntry, kind cg.NodeKind, name, at string) {
		t.Helper()
		if entry == nil {
			t.Fatalf("missing %s %s at %s", kind, name, at)
		}
		if pos := corpusPosition(t, entry.NameLocation); pos != at || entry.Kind != kind || entry.Name != name {
			t.Fatalf("got %s %s at %s, want %s %s at %s", entry.Kind, entry.Name, pos, kind, name, at)
		}
	}
	tick := "tick"
	if want.typeKind == cg.Struct {
		tick = "Tick"
	}
	for i, typ := range []struct{ name, at, tickAt string }{{"Clock", want.clock, want.clockTick}, {"Gauge", want.gauge, want.gaugeTick}} {
		entry := file.Entries[i]
		check(entry, want.typeKind, typ.name, typ.at)
		if len(entry.Children) != 1 {
			t.Fatalf("file view: %s has %d members, want only %s", typ.name, len(entry.Children), tick)
		}
		check(entry.Children[0], cg.Method, tick, typ.tickAt)

		var focused repokit.OutlineReport
		codeQuery(t, root, home, &focused, "outline", "--at", corpusPosition(t, entry.NameLocation))
		if len(focused.Entries) != 1 {
			t.Fatalf("type view: got %d roots for %s", len(focused.Entries), typ.name)
		}
		check(focused.Entries[0], want.typeKind, typ.name, typ.at)
		members := focused.Entries[0].Children
		count := 1
		if typ.name == "Clock" && want.externalReset != "" {
			count++
		}
		if len(members) != count {
			t.Fatalf("type view: %s has %d members, want %d", typ.name, len(members), count)
		}
		check(members[0], cg.Method, tick, typ.tickAt)
		if count == 2 {
			check(members[1], cg.Method, "Reset", want.externalReset)
		}
	}
	check(file.Entries[2], cg.Function, "poll", want.poll)
	check(file.Entries[3], cg.Function, "sample", want.sample)
}

// +case=The public CLI distinguishes unused declarations from cross-file uses and preserves language-specific type relations.
func TestCodeCorpus(t *testing.T) {
	for _, tc := range []struct {
		language          string
		imports, receiver corpusCall

		outline          corpusOutline
		hierarchy        []corpusHierarchy
		idleAt, idleName string
	}{
		{
			language: "go",
			imports:  corpusCall{"app.go:8:6", "tasks/jobs.go:3:6", []string{"app.go:9:2", "app.go:10:2"}},
			receiver: corpusCall{"bound.go:9:6", "bound.go:6:14", []string{"bound.go:9:24"}},
			outline: corpusOutline{
				file: "bound.go", typeKind: cg.Struct,
				clock: "bound.go:3:6", gauge: "bound.go:4:6",
				clockTick: "bound.go:6:14", gaugeTick: "bound.go:7:14",
				poll: "bound.go:9:6", sample: "bound.go:10:6",
				externalReset: "clock.go:3:14",
			},
			hierarchy: []corpusHierarchy{{"types.go:4:6", []string{"extends Reader"}, nil}, {"types.go:9:6", nil, nil}},
			idleAt:    "tasks/jobs.go:4:6", idleName: "Idle",
		},
		{
			language: "python",
			imports:  corpusCall{"app.py:4:5", "tasks.py:1:5", []string{"app.py:5:5", "app.py:6:5"}},
			receiver: corpusCall{"bound.py:9:5", "bound.py:2:9", []string{"bound.py:10:5"}},

			outline: corpusOutline{
				file: "bound.py", typeKind: cg.Class,
				clock: "bound.py:1:7", gauge: "bound.py:5:7",
				clockTick: "bound.py:2:9", gaugeTick: "bound.py:6:9",
				poll: "bound.py:9:5", sample: "bound.py:12:5",
			},
			hierarchy: []corpusHierarchy{{"types_demo.py:4:7", []string{"extends Root"}, []string{"extends Leaf"}}},
			idleAt:    "tasks.py:4:5", idleName: "idle",
		},
		{
			language: "typescript",
			imports:  corpusCall{"app.ts:4:17", "tasks.ts:1:17", []string{"app.ts:5:3", "app.ts:6:3"}},
			receiver: corpusCall{"bound.ts:4:10", "bound.ts:1:15", []string{"bound.ts:4:27"}},
			outline: corpusOutline{
				file: "bound.ts", typeKind: cg.Class,
				clock: "bound.ts:1:7", gauge: "bound.ts:2:7",
				clockTick: "bound.ts:1:15", gaugeTick: "bound.ts:2:15",
				poll: "bound.ts:4:10", sample: "bound.ts:5:10",
			},
			hierarchy: []corpusHierarchy{{"types.ts:2:7", []string{"implements Reader"}, []string{"extends FileStream"}}},
			idleAt:    "tasks.ts:2:10", idleName: "idle",
		},
	} {
		t.Run(tc.language, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", "code", tc.language))); err != nil {
				t.Fatal(err)
			}
			gitCommand(t, root, "init", "-q")
			t.Run("outline", func(t *testing.T) { checkCorpusOutline(t, root, home, tc.outline) })
			t.Run("import_alias", func(t *testing.T) { checkCorpusCalls(t, root, home, tc.imports) })
			t.Run("typed_receiver", func(t *testing.T) { checkCorpusCalls(t, root, home, tc.receiver) })
			if tc.language == "typescript" {
				// +case=Construction selects the explicit body. A mutable field owns
				// its initializer function without proving later dispatch to it.
				// +link=repo://docs/code.md#从声明查调用方
				t.Run("constructor", func(t *testing.T) {
					checkCorpusCalls(t, root, home, corpusCall{"app.ts:11:17", "session.ts:5:3", []string{"app.ts:11:36"}})
					checkCorpusCallSites(t, root, home, "callees", "session.ts:5:3", "session.ts:1:10 at session.ts:5:19")
				})
				t.Run("field_initializer", func(t *testing.T) {
					checkCorpusCalls(t, root, home, corpusCall{"session.ts:6:15", "session.ts:2:10", []string{"session.ts:6:18"}})
					checkCorpusCallSites(t, root, home, "callers", "session.ts:6:15")
				})
				// +case=An overwrite changes the call target on the current
				// instance. A fresh instance uses the class method again.
				// +link=repo://docs/code.md#从声明查调用方
				t.Run("overwritten_method", func(t *testing.T) {
					checkCorpusCalls(t, root, home, corpusCall{"methods.ts:10:3", "methods.ts:5:10", []string{"methods.ts:12:5"}})
					checkCorpusCallSites(t, root, home, "callers", "methods.ts:2:3", "methods.ts:15:3 at methods.ts:18:5")
				})
			}
			if tc.language == "go" {
				// +case=Direct and callback-body calls share the callee and retain distinct callable owners.
				t.Run("closure", func(t *testing.T) {
					const inspect = "callback.go:3:6"
					const callback = "callback.go:4:6"
					const run = "callback.go:6:6"
					const literal = "callback.go:8:15"
					checkCorpusCallSites(t, root, home, "callers", inspect,
						run+" at callback.go:7:2", literal+" at callback.go:8:24")
					checkCorpusCallSites(t, root, home, "callees", run,
						inspect+" at callback.go:7:2", callback+" at callback.go:8:2")
					checkCorpusCallSites(t, root, home, "callees", literal, inspect+" at callback.go:8:24")
					checkCorpusCallSites(t, root, home, "callees", callback, literal+" at callback.go:4:31")
				})
			}
			t.Run("unused_callers", func(t *testing.T) {
				var report repokit.CallersReport
				codeQuery(t, root, home, &report, "callers", "--at", tc.idleAt)
				if corpusPosition(t, report.Target.NameLocation) != tc.idleAt || len(report.Callers) != 0 {
					t.Fatalf("expected unused %s, got %+v", tc.idleAt, report)
				}
			})
			t.Run("dead", func(t *testing.T) {
				path, _, _ := strings.Cut(tc.idleAt, ":")
				var report repokit.DeadcodeReport
				codeQuery(t, root, home, &report, "dead", "--file", path)
				if len(report.Nodes) != 1 || report.Nodes[0].Name != tc.idleName || report.Nodes[0].Location.Path != path {
					t.Fatalf("expected only %s in %s, got %+v", tc.idleName, path, report.Nodes)
				}
			})
			for _, h := range tc.hierarchy {
				t.Run("hierarchy/"+h.at, func(t *testing.T) {
					var report repokit.HierarchyReport
					codeQuery(t, root, home, &report, "hierarchy", "--at", h.at)
					names := func(entries []repokit.HierarchyEntry) []string {
						var edges []string
						for _, e := range entries {
							edges = append(edges, string(e.Relation.Kind)+" "+e.Type.Name)
						}
						return edges
					}
					if corpusPosition(t, report.Target.NameLocation) != h.at || !slices.Equal(names(report.Parents), h.parents) || !slices.Equal(names(report.Children), h.children) {
						t.Errorf("got parents %v, children %v; want %v, %v", names(report.Parents), names(report.Children), h.parents, h.children)
					}
				})
			}
		})
	}
}
