package repokit_test

import (
	"context"
	"reflect"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// +case=The file groups a same-file receiver once; selecting its type adds only methods belonging to that package.
func TestCodeOutlineGoMembers(t *testing.T) {
	root := fixture(t)
	put(t, root, "pkg/box.go", "package box\ntype Box struct { Value int }\nfunc Free() {}\nfunc (Box) Get() {}\n")
	put(t, root, "pkg/methods.go", "package box\nfunc (*Box) Set() {}")
	put(t, root, "other/box.go", "package box\ntype Box struct{}\nfunc (Box) Other() {}\n")
	input := repokit.InputRequest{Repository: root}
	target := repokit.OutlineTarget{Path: "pkg/box.go"}
	r, err := repokit.CodeOutline(context.Background(), input, target)
	if err != nil || len(r.Entries) != 2 || r.Entries[0].Name != "Box" || r.Entries[1].Name != "Free" {
		t.Fatalf("file: %+v, %v", r, err)
	}
	box := r.Entries[0]
	if len(box.Children) != 2 || box.Children[0].Name != "Value" || box.Children[1].Name != "Get" {
		t.Fatalf("file members: %+v", box.Children)
	}
	target.Line, target.Column = box.NameLocation.Line, box.NameLocation.Column
	r, err = repokit.CodeOutline(context.Background(), input, target)
	if err != nil || len(r.Entries) != 1 || len(r.Entries[0].Children) != 3 {
		t.Fatalf("type: %+v, %v", r, err)
	}
	if set := r.Entries[0].Children[2]; set.Name != "Set" || set.Location.Path != "pkg/methods.go" || set.Location.Line != 2 {
		t.Fatalf("external method: %+v", set)
	}
}

// +case=An existing graph can be projected without any repository checkout. Same-named nested declarations retain distinct owners.
func TestOutlineFromGraph(t *testing.T) {
	const source = "class A:\n    class Inner:\n        flag = 'secret'\n        def first(self): pass\nclass B:\n    class Inner:\n        def second(self): pass\n"
	ctx := context.Background()
	g, _, err := cg.Analyze(ctx, "review-before", []cg.Document{{Path: "nested.py", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := repokit.OutlineFromGraph(ctx, g, repokit.OutlineTarget{Path: "nested.py"})
	if err != nil || r.Snapshot != "review-before" || len(r.Entries) != 2 {
		t.Fatalf("file: %+v, %v", r, err)
	}
	for _, root := range r.Entries {
		if len(root.Children) != 1 || root.Children[0].Name != "Inner" {
			t.Fatalf("missing nested type: %+v", root)
		}
		inner := root.Children[0]
		focused, err := repokit.OutlineFromGraph(ctx, g, repokit.OutlineTarget{Path: "nested.py", Line: inner.NameLocation.Line, Column: inner.NameLocation.Column})
		if err != nil || len(focused.Entries) != 1 || !reflect.DeepEqual(focused.Entries[0], inner) {
			t.Fatalf("wrong owner: %+v, %v", focused, err)
		}
	}
	a, b := r.Entries[0].Children[0].Children, r.Entries[1].Children[0].Children
	if len(a) != 2 || a[0].Name != "flag" || a[0].Signature != "" || a[1].Name != "first" || len(b) != 1 || b[0].Name != "second" {
		t.Fatalf("unexpected members: %+v, %+v", a, b)
	}
	for _, target := range []repokit.OutlineTarget{{Path: "nested.py", Components: []string{"."}}, {Path: "../nested.py"}, {Path: "nested.py", Line: 1}, {Path: "nested.py", Line: 7, Column: 13}, {Path: "absent.py"}} {
		if _, err := repokit.OutlineFromGraph(ctx, g, target); err == nil {
			t.Errorf("accepted %+v", target)
		}
	}
}

// +case=An out-of-line member retains its owner across files; equal line numbers in another file and the exclusive end of a declaration never match.
func TestOutlineEntriesInRange(t *testing.T) {
	field := &repokit.OutlineEntry{Name: "ID", Location: cg.Location{Path: "types.go", Line: 3, EndLine: 3, EndColumn: 12}}
	method := &repokit.OutlineEntry{Name: "Run", Location: cg.Location{Path: "methods.go", Line: 3, EndLine: 8, EndColumn: 1}}
	owner := &repokit.OutlineEntry{Name: "Service", Location: cg.Location{Path: "types.go", Line: 2, EndLine: 4, EndColumn: 2}, Children: []*repokit.OutlineEntry{field, method}}
	report := repokit.OutlineReport{Entries: []*repokit.OutlineEntry{owner}}
	for _, tc := range []struct {
		path       string
		start, end int
		child      string
	}{
		{"methods.go", 3, 7, "Run"}, {"types.go", 3, 3, "ID"}, {"methods.go", 8, 8, ""}, {"other.go", 3, 7, ""}, {"methods.go", 0, 3, ""}, {"methods.go", 5, 4, ""},
	} {
		got := report.EntriesInRange(tc.path, tc.start, tc.end)
		if tc.child == "" {
			if len(got) != 0 {
				t.Errorf("unexpected match for %+v", tc)
			}
			continue
		}
		if len(got) != 1 || got[0].Name != "Service" || len(got[0].Children) != 1 || got[0].Children[0].Name != tc.child {
			t.Errorf("wrong subtree for %+v: %+v", tc, got)
		}
	}
	if got := report.EntriesInRange("types.go", 2, 2); len(got) != 1 || len(got[0].Children) != 0 || len(owner.Children) != 2 {
		t.Fatal("owner-only range or original tree changed")
	}
}

// +case=Typed binding headers keep their types and omit the initializer in file navigation.
func TestOutlineBindingHeaders(t *testing.T) {
	for _, tc := range []struct{ path, source, name, header string }{
		{"vars.go", "package demo\nvar Count int = 123\n", "Count", "var Count int"},
		{"vars.ts", "export const limit: number = 123;", "limit", "export const limit: number"},
	} {
		ctx := context.Background()
		g, _, err := cg.Analyze(ctx, "source", []cg.Document{{Path: tc.path, Content: []byte(tc.source)}}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := repokit.OutlineFromGraph(ctx, g, repokit.OutlineTarget{Path: tc.path})
		if err != nil || len(r.Entries) != 1 {
			t.Fatalf("%s: %+v %v", tc.path, r, err)
		}
		if n := r.Entries[0]; n.Name != tc.name || n.Signature != tc.header {
			t.Errorf("%s: got %s %q; want %s %q", tc.path, n.Name, n.Signature, tc.name, tc.header)
		}
	}
}

// +case=Component ownership for an outline comes from the requested revision, including Makefile-only boundaries.
func TestOutlineComponentOwnership(t *testing.T) {
	root := fixture(t)
	put(t, root, "pkg/box.go", "package box\ntype Box struct{}\n")
	git(t, root, "add", ".")
	git(t, root, "commit", "-qm", "box")
	put(t, root, "pkg/Makefile", "")
	target := repokit.OutlineTarget{Components: []string{"."}, Path: "pkg/box.go"}
	input := repokit.InputRequest{Repository: root, Head: "HEAD"}
	if r, err := repokit.CodeOutline(t.Context(), input, target); err != nil || len(r.Entries) != 1 {
		t.Fatalf("commit: %v %v", r, err)
	}
	input.Head = ""
	if _, err := repokit.CodeOutline(t.Context(), input, target); err == nil {
		t.Fatal("accepted nested component in working tree")
	}
	target.Components = []string{"pkg"}
	if r, err := repokit.CodeOutline(t.Context(), input, target); err != nil || len(r.Entries) != 1 {
		t.Fatalf("working tree: %v %v", r, err)
	}
}
