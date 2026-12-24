package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go/worktree"
)

func TestWorktreeOverlapCLI(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	root := fixture(t)
	run := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		code := Execute(context.Background(), append([]string{"worktree", "overlap", "--repo", root}, args...), nil, &out, &stderr)
		if code != want {
			t.Fatalf("exit %d want %d: %s %s", code, want, out.String(), stderr.String())
		}
		return out.String()
	}
	run(2, "primary")
	run(1, "primary", "missing")
	if s := run(0); !strings.Contains(s, "0 pairs") {
		t.Fatal(s)
	}
	side := filepath.Join(root, ".worktrees", "client")
	gitCommand(t, root, "worktree", "add", "-qb", "topic", side, "HEAD")
	put(t, side, "source file.ts", "export function a() { return 3; }\nexport function b() { return 2; }\n")
	put(t, root, "source file.ts", "export function a() { return 4; }\nexport function b() { return 2; }\n")
	raw := run(0, "--json")
	var r worktree.OverlapReport
	if err := json.Unmarshal(resultData(t, []byte(raw)), &r); err != nil || len(r.Pairs) != 1 || len(r.Pairs[0].Files) != 1 || r.Pairs[0].Files[0].Path != "source file.ts" {
		t.Fatal(err, raw)
	}
	if s := run(0, "client", "primary"); !strings.Contains(s, "client / primary") || !strings.Contains(s, "shared base lines 1-1") {
		t.Fatal(s)
	}
}
