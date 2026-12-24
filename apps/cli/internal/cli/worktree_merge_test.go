package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compforge/repokit/toolkit/go/worktree"
)

func TestWorktreeMergeCLI(t *testing.T) {
	t.Setenv("REPOKIT_HOME", t.TempDir())
	root := fixture(t)
	side := filepath.Join(root, ".worktrees", "side")
	gitCommand(t, root, "worktree", "add", "-qb", "feature", side, "HEAD")
	put(t, side, "new, file", "new\n")
	execute := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		code := Execute(context.Background(), append([]string{"worktree", "merge"}, args...), nil, &out, &stderr)
		if code != want {
			t.Fatalf("exit %d, want %d: %s %s", code, want, out.String(), stderr.String())
		}
		return out.String()
	}
	execute(2, "side")
	execute(2, "side", "--repo", root, "--tree=")
	execute(2, "side", "--repo", root, "--mode", "files")
	flags := []string{"--repo", root, "--mode", "files", "--file", "new, file"}
	raw := execute(0, append([]string{"side", "--dry-run", "--json"}, flags...)...)
	var p worktree.MergeReport
	if err := json.Unmarshal(resultData(t, []byte(raw)), &p); err != nil || p.Source.Tree == "" || p.Status != "ready" || p.WriteAttempted || p.Applied || len(p.Paths) != 1 {
		t.Fatal(err, raw)
	}
	if _, err := os.Stat(filepath.Join(root, "new, file")); !os.IsNotExist(err) {
		t.Fatal("preview wrote a file", err)
	}
	raw = execute(1, append([]string{"side", "--tree", p.Target.Tree, "--json"}, flags...)...)
	if !strings.Contains(raw, "worktree.merge_changed") {
		t.Fatal(raw)
	}
	out := execute(0, append([]string{"side", "--tree", p.Source.Tree}, flags...)...)
	b, err := os.ReadFile(filepath.Join(root, "new, file"))
	if !strings.Contains(out, "applied=true") || !strings.Contains(out, p.Tree) || err != nil || string(b) != "new\n" {
		t.Fatal(out, err)
	}
	put(t, side, "source file.ts", "incoming\n")
	execute(0, "side", "--repo", root)
	b, err = os.ReadFile(filepath.Join(root, "source file.ts"))
	if err != nil || string(b) != "incoming\n" {
		t.Fatal(err, string(b))
	}
	put(t, root, "source file.ts", "ours\n")
	put(t, side, "source file.ts", "theirs\n")
	raw = execute(1, "side", "--repo", root, "--json")
	var response commandResult
	if err := json.Unmarshal([]byte(raw), &response); err != nil || response.Error == nil || response.Error.Code != "worktree.merge_conflict" || !strings.Contains(raw, "source file.ts") {
		t.Fatal(raw, err)
	}
}
