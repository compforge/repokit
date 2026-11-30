package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/compforge/repokit/toolkit/go/forge/model"
	"github.com/compforge/repokit/toolkit/go/forge/pr"
	repostate "github.com/compforge/repokit/toolkit/go/state"
)

// +case=`Listing warms point reads. A metadata refresh cannot extend a head check's lifetime or erase omitted list facts.`
func TestListWarmsShowAndDetailsAgeIndependently(t *testing.T) {
	ctx := context.Background()
	row := map[string]any{}
	if err := json.Unmarshal([]byte(githubFixture(1, "open")), &row); err != nil {
		t.Fatal(err)
	}
	row["body"] = "point body"
	row["draft"] = false
	row["merge_commit_sha"] = "preview"
	row["base"].(map[string]any)["sha"] = "base1"
	point, lists, commits, checks := 0, 0, 0, 0
	head := "abc"
	checkState := "IN_PROGRESS"
	partial := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/repo/pulls":
			lists++
			listed := map[string]any{}
			for k, v := range row {
				listed[k] = v
			}
			if partial {
				delete(listed, "body")
			}
			_ = json.NewEncoder(w).Encode([]any{listed})
		case "/repos/acme/repo/pulls/1":
			point++
			_ = json.NewEncoder(w).Encode(row)
		case "/graphql":
			var q struct {
				Query     string
				Variables struct{ Cursor *string }
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
				return
			}
			if strings.Contains(q.Query, "PullRequestCommits") {
				commits++
				next := q.Variables.Cursor == nil
				oid := head
				if next {
					oid = "earlier"
				}
				fmt.Fprintf(w, `{"data":{"repository":{"pullRequest":{"headRefOid":%q,"baseRefOid":"base1","baseRefName":"main","commits":{"nodes":[{"commit":{"oid":%q,"messageHeadline":"title"}}],"pageInfo":{"hasNextPage":%t,"endCursor":"end"}}}}}}`, head, oid, next)
			} else {
				checks++
				fmt.Fprintf(w, `{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"oid":%q,"statusCheckRollup":{"contexts":{"nodes":[{"name":"build","status":%q},{"context":"lint","state":"SUCCESS"}],"pageInfo":{"hasNextPage":false}}}}}]}}}}}`, head, checkState)
			}
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	config := Config{Host: "github.com", Token: "a", APIHost: server.URL, Home: t.TempDir()}
	listClient, _ := NewClient(config)
	showClient, _ := NewClient(config)
	list := func() {
		t.Helper()
		if _, err := listClient.List(ctx, "acme/repo", "all", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	show := func(options DetailOptions, age time.Duration) PullRequestDetails {
		t.Helper()
		result, err := showClient.LoadDetails(ctx, "acme/repo", 1, age, options)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	both := DetailOptions{Commits: true, Checks: true}
	list()
	basic := show(DetailOptions{}, time.Hour)
	if lists != 1 || point != 0 || commits != 0 || checks != 0 || basic.Commits != nil || basic.Checks != nil || basic.MergeCommitSHA != "" {
		t.Fatal(basic, lists, point, commits, checks)
	}
	detail := show(both, time.Hour)
	if len(*detail.Commits) != 2 || (*detail.Commits)[1].SHA != head || len(*detail.Checks) != 2 || (*detail.Checks)[1].Name != "lint" {
		t.Fatal(detail)
	}
	show(both, time.Hour)
	if point != 0 || commits != 2 || checks != 1 {
		t.Fatal(point, commits, checks)
	}
	key := model.Key{Repository: showClient.Repository("acme/repo"), Number: 1}
	_, path, connection := showClient.observationLocation(key)
	checkPath := filepath.Join(filepath.Dir(path), "details", "checks", connection+".json")
	var cached detailRecord[pr.Check]
	if _, err := repostate.Read(checkPath, &cached); err != nil {
		t.Fatal(err)
	}
	cached.ObservedAt = time.Now().Add(-2 * time.Hour)
	if err := repostate.WithLock(ctx, checkPath, func(owned func() error) error { return repostate.Write(checkPath, cached, owned) }); err != nil {
		t.Fatal(err)
	}
	checkState = "COMPLETED"
	list()
	detail = show(both, time.Hour)
	if checks != 2 || commits != 2 || point != 0 || (*detail.Checks)[0].Status != checkState {
		t.Fatal(checks, commits, point, detail)
	}
	partial = true
	list()
	record, _, err := showClient.readObservation(key, path, connection)
	if err != nil || record.Observation.Snapshot.Body != "point body" || record.Observation.Snapshot.DetailsComplete {
		t.Fatal(record, err)
	}
	show(DetailOptions{}, time.Hour)
	if point != 1 {
		t.Fatal("sparse row masked point data", point)
	}
	head = "new"
	row["head"].(map[string]any)["sha"] = head
	partial = false
	list()
	detail = show(both, time.Hour)
	if commits != 4 || checks != 3 || (*detail.Commits)[1].SHA != head {
		t.Fatal(commits, checks, detail)
	}
	show(both, 0)
	if point != 2 || commits != 6 || checks != 4 {
		t.Fatal(point, commits, checks)
	}
	head = "raced"
	if _, err := showClient.LoadDetails(ctx, "acme/repo", 1, 0, both); err == nil {
		t.Fatal("wrong revision accepted")
	}
	// A TypeScript observer may already own richer point data at this connection.
	var shared map[string]any
	if _, err := repostate.Read(path, &shared); err != nil {
		t.Fatal(err)
	}
	snapshot := shared["observation"].(map[string]any)["snapshot"].(map[string]any)
	delete(snapshot, "key")
	snapshot["conflictState"] = "clean"
	if err := repostate.WithLock(ctx, path, func(owned func() error) error { return repostate.Write(path, shared, owned) }); err != nil {
		t.Fatal(err)
	}
	list()
	var reread map[string]any
	if _, err := repostate.Read(path, &reread); err != nil {
		t.Fatal(err)
	}
	if reread["observation"].(map[string]any)["snapshot"].(map[string]any)["conflictState"] != "clean" {
		t.Fatal("list replaced another SDK's richer point observation")
	}

}
func TestGitLabMergedDetails(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests/2/commits"):
			fmt.Fprint(w, `[{"id":"tip","title":"change"}]`)
		case strings.HasSuffix(r.URL.Path, "/repository/commits/tip/statuses"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(r.URL.Path, "/merge_requests/2"):
			fmt.Fprint(w, `{"iid":2,"state":"merged","sha":"tip","target_branch":"main","source_project_id":2,"target_project_id":2,"merged_at":"2026-11-30T00:00:00Z","merge_commit_sha":"merged","web_url":"https://gitlab.example/acme/repo/-/merge_requests/2"}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c, _ := NewClient(Config{Host: "gitlab.example", APIHost: server.URL, Home: t.TempDir()})
	got, err := c.LoadDetails(context.Background(), "acme/repo", 2, time.Hour, DetailOptions{Commits: true, Checks: true})
	if err != nil || got.MergedAt == "" || got.MergeCommitSHA != "merged" || got.Checks == nil || *got.Checks == nil || len(*got.Checks) != 0 || (*got.Commits)[0].SHA != "tip" || calls != 4 {
		t.Fatal(got, err, calls)
	}
}
