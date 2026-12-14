package fragments

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSplitWithoutGraphClassifiesSource(t *testing.T) {
	for _, tc := range []struct {
		path, source string
		want         []Kind
	}{
		{"types.go", "package p\ntype User struct { Name string }\ntype Store interface { Save(User) error }\nfunc New() User {return User{}}\n", []Kind{Struct, Interface, Function}},
		{"types.ts", "export interface Store { save(): void }\nexport class User { name: string }\n", []Kind{Interface, Class}},
		{"types.py", "class User:\n    pass\ndef save():\n    pass\n", []Kind{Class, Function}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			fs, err := Split(context.Background(), added(tc.path, tc.source))
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[Kind]bool{}
			for _, f := range fs {
				for kind := range f.Counts().After {
					kinds[kind] = true
				}
			}
			for _, kind := range tc.want {
				if !kinds[kind] {
					t.Fatalf("missing %s in %+v", kind, fs)
				}
			}
			b, err := json.Marshal(fs)
			if err != nil {
				t.Fatal(err)
			}
			for _, graphField := range []string{"node_id", "snapshot", "symbol_id"} {
				if strings.Contains(string(b), graphField) {
					t.Fatalf("graph field leaked: %s", b)
				}
			}
		})
	}
}

func TestMetadataOnlyIsUnknownAndPreservesStatus(t *testing.T) {
	fs, err := Split(context.Background(), Change{OldPath: "a", NewPath: "b", IsRenamed: true, OldContentKnown: true})
	if err != nil || len(fs) != 1 || !fs[0].Counts().Only(Unknown) || fs[0].Status != "renamed" {
		t.Fatal(fs, err)
	}
}

func added(path, source string) Change {
	lines := strings.Split(strings.TrimSuffix(source, "\n"), "\n")
	return Change{NewPath: path, IsNew: true, NewFileContent: source, Diff: fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s\n", len(lines), strings.Join(lines, "\n+")), Insertions: int64(len(lines))}
}

func TestCountsPreserveReplacementDeletionAndSharedElements(t *testing.T) {
	f := Fragment{Before: []Element{{Kind: Class}}, After: []Element{{Kind: Interface}}}
	c := f.Counts()
	if c.Before[Class] != 1 || c.After[Interface] != 1 || c.After[Class] != 0 || c.Only(Import) {
		t.Fatal(c)
	}
	f.After = nil
	if !f.Counts().Only(Class) {
		t.Fatal(f.Counts())
	}
	f = Fragment{Diff: "@@ -0,0 +1 @@\n+do_unknown()\n"}
	if !f.Counts().Only(Unknown) {
		t.Fatal(f.Counts())
	}
	b, err := json.Marshal(f)
	if err != nil || !strings.Contains(string(b), `"counts":{"before":{},"after":{"unknown":1}}`) {
		t.Fatal(string(b), err)
	}
	imp := Fragment{Path: "app.py", After: []Element{{Path: "app.py", Kind: Import, Span: Span{1, 1}}}, Diff: "@@ -0,0 +1 @@\n+import json\n"}
	imp.After = append(imp.After, imp.After[0])
	counts := imp.Counts()
	if counts.After[Import] != 1 || !counts.Only(Import) {
		t.Fatal(counts)
	}
	if (ElementCounts{}).Only(Import) {
		t.Fatal("empty counts classified as import-only")
	}
}
