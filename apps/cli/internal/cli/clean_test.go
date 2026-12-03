package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/compforge/quality-harness/sdks/go/common"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/compforge/repokit/toolkit/go/state"
)

func TestCleanEnvelopeDryRunAndPartialFailure(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "repositories", "idle")
	os.MkdirAll(root, 0700)
	data, _ := json.Marshal(map[string]any{"version": 1, "lastAccessAt": time.Now().Add(-40 * 24 * time.Hour).Unix(), "checkouts": map[string]any{}})
	os.WriteFile(filepath.Join(root, "access.json"), data, 0600)
	os.WriteFile(filepath.Join(root, "metadata.json"), []byte("{}"), 0600)
	broken := filepath.Join(home, "repositories", "broken")
	os.MkdirAll(broken, 0700)
	os.WriteFile(filepath.Join(broken, "access.json"), []byte("broken"), 0600)
	for _, dry := range []bool{true, false} {
		args := []string{"clean", "--home", home, "--json"}
		if dry {
			args = append(args, "--dry-run")
		}
		var out, stderr bytes.Buffer
		code := Execute(context.Background(), args, strings.NewReader(""), &out, &stderr)
		var result commandResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err, out.String())
		}
		if code != 1 || result.Outcome != "partial" || result.Command != "repocli clean" || len(result.Diagnostics) != 1 || result.Error != nil {
			t.Fatal(code, out.String(), stderr.String())
		}
		if dry {
			got, _ := os.ReadFile(filepath.Join(root, "access.json"))
			if !bytes.Equal(got, data) {
				t.Fatal("dry run refreshed activity")
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, "metadata.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
func TestCleanArgumentErrorsAndEmptyHome(t *testing.T) {
	home := t.TempDir()
	for _, flags := range [][]string{
		{"--inactive-days", "0"}, {"--inactive-days", "-1"}, {"--inactive-days", "36501"},
		{"--max-count", "-1"}, {"--max-prepared", "-1"}, {"--max-count", "1", "--max-prepared", "2"},
	} {
		var out, stderr bytes.Buffer
		args := append([]string{"clean", "--home", home, "--json"}, flags...)
		code := Execute(context.Background(), args, nil, &out, &stderr)
		var result commandResult
		json.Unmarshal(out.Bytes(), &result)
		if code != 2 || result.Error == nil || result.Error.Code != "usage.invalid_argument" {
			t.Fatal(code, out.String())
		}
	}
	var out, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"clean", "--home", home, "--json"}, nil, &out, &stderr); code != 0 {
		t.Fatal(out.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(home, "repositories")); !os.IsNotExist(err) {
		t.Fatal("clean created repository records")
	}
}

// +case=One-shot cleanup limits apply per clone and omitted limits still come from each repository.
func TestCleanWorktreeLimitOverrides(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	repo := fixture(t)
	gitCommand(t, repo, "remote", "add", "origin", "https://github.com/example/cleanup-limits.git")
	linked := filepath.Join(t.TempDir(), "linked")
	gitCommand(t, repo, "worktree", "add", "-b", "linked", linked)
	put(t, linked, "node_modules/pkg/index.js", "")
	if err := state.SaveWorktreePolicy(ctx, repo, home, state.WorktreePolicy{MaxCount: 2, MaxPrepared: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.Observe(ctx, repo, home, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		flags    []string
		maxCount int
		action   string
	}{
		{"global overrides prepared", []string{"--max-prepared", "0"}, 2, "release_environment"},
		{"scoped overrides count", []string{"--repo", repo, "--max-count", "1"}, 1, ""},
		{"global overrides both", []string{"--max-count", "0", "--max-prepared", "0"}, 0, "remove_worktree"},
		{"repository defaults survive overrides", nil, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			args := append([]string{"clean", "--home", home, "--dry-run", "--json"}, tc.flags...)
			if code := Execute(ctx, args, nil, &out, &stderr); code != 0 {
				t.Fatalf("exit %d: %s %s", code, &out, &stderr)
			}
			var report state.CleanReport
			if err := json.Unmarshal(resultData(t, out.Bytes()), &report); err != nil {
				t.Fatal(err)
			}
			var counts []int
			for _, c := range report.Counts {
				if c.Resource == "checkout" {
					counts = append(counts, c.MaxCount)
				}
			}
			if len(counts) != 1 || counts[0] != tc.maxCount {
				t.Fatalf("checkout limits: %v", counts)
			}
			action := ""
			for _, a := range report.Actions {
				if a.Branch == "linked" && a.Status == "planned" {
					action = a.Action
				}
			}
			if action != tc.action {
				t.Fatalf("want %q for linked worktree, got %+v", tc.action, report.Actions)
			}
		})
	}
}

func TestRepositoryCommandRecordsSelectedCheckoutAccess(t *testing.T) {
	repo := fixture(t)
	home := t.TempDir()
	var out, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"inspect", "--repo", repo, "--home", home, "--json"}, nil, &out, &stderr); code != 0 {
		t.Fatal(code, out.String(), stderr.String())
	}
	paths, err := filepath.Glob(filepath.Join(home, "repositories", "*", "access.json"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	var value struct {
		LastAccessAt float64 `json:"lastAccessAt"`
	}
	data, _ := os.ReadFile(paths[0])
	if err = json.Unmarshal(data, &value); err != nil || value.LastAccessAt <= 0 {
		t.Fatal(string(data), err)
	}
	out.Reset()
	stderr.Reset()
	if code := Execute(context.Background(), []string{"validate", "--history", "--repo", repo, "--home", home}, nil, &out, &stderr); code != 0 {
		t.Fatal(code, out.String(), stderr.String())
	}
	after, _ := os.ReadFile(paths[0])
	if !bytes.Equal(data, after) {
		t.Fatal("history query renewed access")
	}

}

// +case=Global and single-clone worktree maintenance require no Forge credentials.
func TestCleanWorktreesWithoutForgeCredentials(t *testing.T) {
	repo := fixture(t)
	home := t.TempDir()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	gitCommand(t, repo, "remote", "add", "origin", "https://github.com/example/cleanup-fixture.git")
	if _, err := state.Observe(context.Background(), repo, home, false); err != nil {
		t.Fatal(err)
	}
	for _, entry := range [][]string{{"clean"}, {"worktree", "clean"}} {
		args := append(entry, "--repo", repo, "--home", home, "--dry-run", "--json")
		var out, stderr bytes.Buffer
		code := Execute(context.Background(), args, nil, &out, &stderr)
		var result commandResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 || result.Outcome != "succeeded" {
			t.Fatal(err, code, out.String(), stderr.String())
		}
	}
}

// +case=Unknown activity expires despite recent cache writes; active state locks are successful skips.
func TestCleanTextStateProtectionIsNotFailure(t *testing.T) {
	for _, reason := range []string{"inactive", "state_locked"} {
		t.Run(reason, func(t *testing.T) {
			home := t.TempDir()
			directory := filepath.Join(home, "repositories", "idle")
			if err := os.MkdirAll(directory, 0700); err != nil {
				t.Fatal(err)
			}
			if reason == "state_locked" {
				if err := os.MkdirAll(state.RepositoryLock(directory, "cleanup")+".lock", 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(directory, "metadata.json"), []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			code := Execute(context.Background(), []string{"clean", "--home", home, "--dry-run"}, nil, &out, &stderr)
			if code != 0 || !strings.Contains(out.String(), reason) || strings.Contains(stderr.String(), "cleanup incomplete") {
				t.Fatal(code, out.String(), stderr.String())
			}
			if _, err := os.Stat(directory); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// +case=Worktree timeouts do not impose a deadline on repository cache reclamation.
func TestCleanTimeoutDoesNotBoundRepositoryCache(t *testing.T) {
	home := t.TempDir()
	key := "cache"
	if err := os.MkdirAll(filepath.Join(home, "repositories", key), 0700); err != nil {
		t.Fatal(err)
	}
	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- state.WithLock(context.Background(), filepath.Join(home, "locks", "activity", key), func(func() error) error {
			close(ready)
			<-release
			return nil
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	timer := time.AfterFunc(150*time.Millisecond, func() { close(release) })
	defer timer.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out, stderr bytes.Buffer
	code := Execute(ctx, []string{"clean", "--home", home, "--timeout", "20ms", "--json"}, nil, &out, &stderr)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var result struct {
		Outcome string            `json:"outcome"`
		Data    state.CleanReport `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err, out.String())
	}
	if code != 0 || result.Outcome != "succeeded" || len(result.Data.Errors) != 0 {
		t.Fatal(code, out.String(), stderr.String())
	}
}

// +case=Global clean resolves a cached PR through Home configuration without any local checkout, and only removes comments after a live merged response.
func TestCleanMergedCommentsWithoutCheckout(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	repository := common.Repository{Forge: common.Forge{Name: "gitlab"}, Path: "acme/repo"}
	key := state.RepositoryKey("gitlab", "acme/repo")
	if err := state.RecordRepositoryAccess(ctx, home, key); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(home, "repositories", key)
	if err := state.Write(filepath.Join(directory, "repository.json"), repository, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	comments := filepath.Join(directory, "prs", "7", "comments")
	if err := os.MkdirAll(filepath.Join(comments, "note"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(comments, "note", "connection.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"forges":{"gitlab.com":{"provider":"gitlab","token":"fixture"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	merged := false
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.EscapedPath() != "/projects/acme%2Frepo/merge_requests/7" || r.Header.Get("PRIVATE-TOKEN") != "fixture" {
			t.Errorf("unexpected Forge request %s %s", r.Method, r.URL)
			w.WriteHeader(400)
			return
		}
		status := "opened"
		if merged {
			status = "merged"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"iid": 7, "state": status, "web_url": "https://gitlab.com/acme/repo/-/merge_requests/7"})
	}))
	defer server.Close()
	for _, stage := range []string{"open", "dry", "merged"} {
		merged = stage != "open"
		args := []string{"clean", "--home", home, "--api-host", server.URL, "--json"}
		if stage == "dry" {
			args = append(args, "--dry-run")
		}
		var out, stderr bytes.Buffer
		code := Execute(ctx, args, nil, &out, &stderr)
		if code != 0 {
			t.Fatal(code, out.String(), stderr.String())
		}
		var result struct {
			Outcome string
			Data    state.CleanReport
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		action := result.Data.Actions[0]
		expected := map[string]string{"open": "skipped", "dry": "planned", "merged": "completed"}[stage]
		expectedAction := "remove_comment"
		if stage == "open" {
			expectedAction = "retain_repository"
		}
		if result.Outcome != "succeeded" || action.Action != expectedAction || action.Status != expected {
			t.Fatal(out.String())
		}
		_, err := os.Stat(comments)
		if os.IsNotExist(err) != (stage == "merged") {
			t.Fatal(stage, err)
		}
	}
	if calls != 3 {
		t.Fatal(calls)
	}
}
