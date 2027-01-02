package viewer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// +case=The layout opens before analysis completes. Every read is bound to the publication, even when refresh reuses the same source digest.
// +link=repo://docs/view.md
func TestProgressivePublication(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	captured, finish := make(chan error, 1), make(chan struct{})
	g := &repokit.GraphSnapshot{Snapshot: repokit.SnapshotReport{Snapshot: "same"}}
	g.Components = []repokit.Component{{Root: "lib"}}
	s := &server{initial: make(chan struct{}), load: func(ctx context.Context, onCapture OnCapture) (*repokit.GraphSnapshot, error) {
		if onCapture != nil {
			onCapture(g.Repository, g.Snapshot)
			select {
			case <-finish:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return g, nil
	}}
	go s.start(ctx, captured)
	if err := <-captured; err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	w := request(h, "GET", "/api/summary")
	var info overview
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.State != "building" || len(info.Components) != 1 || info.Components[0].Root != "lib" {
		t.Fatal(w.Body.String())
	}
	if request(h, "GET", "/api/graph?level=All").Code != 503 || request(h, "POST", "/api/refresh").Code != 409 {
		t.Fatal("incomplete build was published or overlapped")
	}
	close(finish)
	w = request(h, "GET", "/api/summary?wait")
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.State != "ready" || info.Version == "" {
		t.Fatal(w.Body.String())
	}
	if request(h, "POST", "/api/refresh").Code != 200 {
		t.Fatal("refresh failed")
	}
	for _, path := range []string{"graph", "diagnostics", "source", "evidence"} {
		method := "GET"
		if path == "evidence" {
			method = "POST"
		}
		if got := request(h, method, "/api/"+path+"?version="+url.QueryEscape(info.Version)); got.Code != 409 {
			t.Fatal(path, got.Code)
		}
	}
}

func TestFailedBuildKeepsLayoutAndAllowsRetry(t *testing.T) {
	s := &server{initial: make(chan struct{}), load: func(ctx context.Context, capture OnCapture) (*repokit.GraphSnapshot, error) {
		if capture == nil {
			return &repokit.GraphSnapshot{}, nil
		}
		capture(repokit.Repository{}, repokit.SnapshotReport{Snapshot: "captured"})
		return nil, errors.New("analysis failed")
	}}
	s.start(t.Context(), make(chan error, 1))
	h := s.handler()
	w := request(h, "GET", "/api/summary?wait")
	if !strings.Contains(w.Body.String(), "analysis failed") || !strings.Contains(w.Body.String(), "captured") {
		t.Fatal(w.Body.String())
	}
	if request(h, "POST", "/api/refresh").Code != 200 || s.status.State != "ready" {
		t.Fatal(s.status)
	}
}

func TestDiagnosticPages(t *testing.T) {
	g := &repokit.GraphSnapshot{}
	g.Snapshot.Diagnostics = []repokit.Diagnostic{{Code: "capture", Path: "a.py"}}
	for i := 0; i < pageSize+2; i++ {
		g.Remarks.Missed = append(g.Remarks.Missed, cg.Diagnostic{Code: "dynamic_call", Reason: "receiver_type_unknown", Message: fmt.Sprintf("item-%d", i)})
	}
	g.Remarks.Analysis = []cg.Diagnostic{{Code: "dynamic_call", Resolution: cg.Resolution{Status: cg.StatusDynamic}}}
	s := &server{}
	path := "/api/diagnostics?version=" + url.QueryEscape(s.publish(g).Version)
	h := s.handler()
	for _, tc := range []struct {
		filters      string
		count, total int
		first        string
	}{
		{"&channel=all", pageSize, pageSize + 4, "capture"},
		{"&channel=all&category=unknown&offset=100", 3, pageSize + 3, "dynamic_call"},
		{"&channel=missed&q=TYPE_UNKNOWN&offset=100", 2, pageSize + 2, "dynamic_call"},
		{"&channel=analysis&category=dynamic", 1, 1, "dynamic_call"},
		{"&channel=diagnostic&q=a.py", 1, 1, "capture"},
		{"&channel=missed&category=dynamic", 0, 0, ""},
	} {
		w := request(h, "GET", path+tc.filters)
		var got struct {
			Total int
			Items []struct{ Code string }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Total != tc.total || len(got.Items) != tc.count || tc.count > 0 && got.Items[0].Code != tc.first {
			t.Fatal(tc.filters, w.Body.String())
		}
	}
}

// +case=Drilling down keeps both endpoints in scope. An aggregate proof resolves against the same underlying edge.
func TestScopedGraphAndEvidence(t *testing.T) {
	g := &repokit.GraphSnapshot{}
	g.Components = []repokit.Component{{Root: "."}, {Root: "lib"}, {Root: "isolated"}}
	graph, _, err := cg.Analyze(t.Context(), "scope", []cg.Document{
		{Path: "a.ts", Content: []byte("import { run } from './lib/b'; export function main(){ run() }")},
		{Path: "lib/b.ts", Content: []byte("export function run(){}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	g.Graph = graph.Facts()
	calls := slices.Collect(graph.Symbols().Relations(cg.Calls))
	if len(calls) != 1 {
		t.Fatal(calls)
	}
	proofID := calls[0].ID
	n, r := graph.Size()
	local := graph.Symbols().Within(func(path string) bool { return path == "lib/b.ts" })
	s := &server{}
	token := url.QueryEscape(s.publish(g).Version)
	h := s.handler()
	for _, tc := range []struct {
		query string
		n, e  int
	}{
		{"Component", 2, 0}, {"Directory", 2, 2}, {"Document", 2, 1}, {"Symbol", len(graph.SymbolIDs()), len(slices.Collect(graph.Symbols().Relations()))}, {"All", n, r},
		{"Directory&scope=Component&path=.", 1, 0}, {"Document&scope=Directory&path=lib", 1, 0}, {"Symbol&scope=Document&path=lib/b.ts", len(slices.Collect(local.Nodes())), len(slices.Collect(local.Relations()))},
	} {
		w := request(h, "GET", "/api/graph?version="+token+"&level="+tc.query)
		var got projection
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Nodes) != tc.n || len(got.Relations) != tc.e {
			t.Fatal(tc, w.Body.String())
		}
		if tc.query == "All" {
			want, err := json.Marshal(projection{Nodes: graph.Nodes(), Relations: graph.Relations()})
			if err != nil || !bytes.Equal(w.Body.Bytes(), append(want, '\n')) {
				t.Fatal("stream changed raw facts or their order", err)
			}
		}
		if strings.HasPrefix(tc.query, "Symbol&") {
			if len(got.Contributions) == 0 {
				t.Fatal("lost document contributions")
			}
			for _, node := range got.Nodes {
				if node.Location == nil || node.Location.Path != "lib/b.ts" {
					t.Fatal(node)
				}
			}
		}
		if tc.query == "Document" && !slices.Contains(got.Relations[0].SourceRelationIDs, proofID) {
			t.Fatal(got)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/evidence?version="+token, strings.NewReader(fmt.Sprintf("[%q,%q]", "unknown", proofID)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var got projection
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Nodes) != 2 || len(got.Relations) != 1 || got.Relations[0].ID != proofID {
		t.Fatal(w.Body.String())
	}
}

// +case=Cancellation stops the response without consuming the remaining graph.
func TestCanceledGraphRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen := 0
	rows := func(yield func(int) bool) {
		for i := range 5 {
			seen++
			if i == 1 {
				cancel()
			}
			if !yield(i) {
				return
			}
		}
	}
	var out bytes.Buffer
	if err := writeRows(ctx, bufio.NewWriter(&out), rows); !errors.Is(err, context.Canceled) || seen != 2 {
		t.Fatal(err, seen)
	}
}

// +case=The captured layout and graph share bytes even if a working file changes during the callback.
func TestViewCaptureBeforeAnalysis(t *testing.T) {
	dir := repository(t)
	put(t, dir, "package.json", `{"name":"example"}`)
	session := repokit.ViewSession{Options: repokit.ViewOptions{Components: []string{"."}}}
	var snapshot string
	session.Options.OnCapture = func(repo repokit.Repository, report repokit.SnapshotReport) {
		if len(repo.Components) != 1 || repo.Components[0].Root != "." {
			t.Fatal(repo.Components)
		}
		snapshot = report.Snapshot
		put(t, dir, "app.ts", "export function replaced() {}")
	}
	g, err := session.Graph(t.Context(), dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot == "" || snapshot != g.Snapshot.Snapshot || !strings.Contains(string(g.Sources["app.ts"]), "function entry()") {
		t.Fatal("capture changed during analysis")
	}
}
