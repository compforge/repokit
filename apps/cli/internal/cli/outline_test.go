package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go"
)

func TestOutlineCommand(t *testing.T) {
	root, home := fixture(t), t.TempDir()
	put(t, root, "outline.ts", "class Box {\n  private field: string = 'initializer';\n  run(): void {}\n}\nfunction free() {}")
	run := func(args ...string) (int, string) {
		var out, stderr bytes.Buffer
		code := Execute(context.Background(), append([]string{"code", "outline", "--repo", root, "--home", home}, args...), nil, &out, &stderr)
		return code, out.String()
	}
	code, txt := run("--file", "outline.ts")
	if code != 0 || !strings.Contains(txt, "L1–4  Class") || !strings.Contains(txt, "@1:7") || !strings.Contains(txt, "  L3  Method") || strings.Contains(txt, "initializer") {
		t.Fatalf("text: %d %s", code, txt)
	}
	code, txt = run("--at", "outline.ts:1:7", "--json")
	var envelope struct{ Data repokit.OutlineReport }
	if err := json.Unmarshal([]byte(txt), &envelope); err != nil || code != 0 || len(envelope.Data.Entries) != 1 || len(envelope.Data.Entries[0].Children) != 2 {
		t.Fatalf("JSON: %d %s, %v", code, txt, err)
	}
	for _, args := range [][]string{nil, {"--at", "outline.ts:1:7", "--file", "outline.ts"}, {"--file", "absent.ts"}, {"--at", "outline.ts:5:10"}} {
		if code, _ := run(args...); code == 0 {
			t.Errorf("accepted %v", args)
		}
	}
}
