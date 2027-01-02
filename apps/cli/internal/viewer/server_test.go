package viewer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	shared "github.com/compforge/codegraph/pkg"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go"
)

func repository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	files := map[string]string{
		".gitignore":    "ignored.ts\n",
		"ignored.ts":    "export function secret() {}",
		"lib.ts":        "export interface Contract { run(): void; }\nexport class Base { run() {} }\n",
		"app.ts":        "import { Base, Contract } from './lib';\nexport class Child extends Base implements Contract { run() {} }\nexport function work() {}\nexport function entry() { work(); return work; }\n",
		"notes.unknown": "Captured text without a grammar.\n",
	}
	for name, content := range files {
		put(t, dir, name, content)
	}
	return dir
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func loader(dir string) Loader {
	return func(ctx context.Context) (*repokit.GraphSnapshot, error) {
		return repokit.Graph(ctx, repokit.InputRequest{Repository: dir}, 100)
	}
}

func request(h http.Handler, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://localhost"+path, nil)
	req.Header.Set("X-Repocli-View", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// +case=`The viewer preserves shared graph identities, relation evidence and local diagnostics`
func TestGraphAndSourceAPI(t *testing.T) {
	dir := repository(t)
	put(t, dir, "package.json", `{"devDependencies":{"typescript":"*"},"packageManager":"pnpm@10.0.0"}`)
	graph, err := loader(dir)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s := &server{current: graph, load: loader(dir)}
	h := s.handler()
	w := request(h, "GET", "/api/graph")
	var got repokit.GraphSnapshot
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(got.Components) != 1 || got.Components[0].Name != "." || (*got.Components[0].Tools)[0].Name != "pnpm" {
		t.Fatalf("missing prepared context: %+v", got.Snapshot)
	}
	kinds := map[shared.RelationKind]bool{}
	for _, r := range got.Relations {
		kinds[r.Kind] = true
		if r.ID == "" || len(r.Evidence) == 0 || r.Confidence == "" || r.Kind != shared.LocatedIn && r.Location.Path == "" {
			t.Fatalf("lost evidence: %+v", r)
		}
	}
	for _, kind := range []shared.RelationKind{shared.LocatedIn, shared.Contains, shared.Imports, shared.Calls, shared.Extends, shared.Implements} {
		if !kinds[kind] {
			t.Fatalf("missing %s: %+v", kind, got.Relations)
		}
	}
	if !kinds[shared.Reads] {
		t.Fatal("missing value dependencies")
	}
	hasDocument, hasDiagnostic := false, false
	for _, n := range got.Nodes {
		if n.Location != nil && n.Location.Path == "ignored.ts" {
			t.Fatal("ignored source was included")
		}
		if n.Kind == shared.DocumentNodeKind && n.Location != nil && n.Location.Path == "notes.unknown" {
			hasDocument = true
		}
	}
	for _, d := range got.Diagnostics {
		if d.Code == "unsupported_language" && d.Location.Path == "notes.unknown" {
			hasDiagnostic = true
		}
	}
	if !hasDocument || hasDiagnostic {
		t.Fatal("grammarless document must remain context without a parser diagnosis")
	}
	if strings.Contains(w.Body.String(), "Captured text without") {
		t.Fatal("graph response leaked source body")
	}
	q := "/api/source?" + url.Values{"snapshot": {got.Snapshot.Snapshot}, "path": {"app.ts"}}.Encode()
	put(t, dir, "app.ts", "export function changed() {}\n")
	put(t, dir, "package.json", `{"devDependencies":{"typescript":"*"},"packageManager":"yarn@1.0.0"}`)
	if (*s.snapshot().Components[0].Tools)[0].Name != "pnpm" {
		t.Fatal("context changed before refresh")
	}

	if w = request(h, "GET", q); w.Code != 200 || !strings.Contains(w.Body.String(), "entry()") || strings.Contains(w.Body.String(), "changed()") {
		t.Fatal("source drifted from graph", w.Body.String())
	}
	if w = request(h, "POST", "/api/refresh"); w.Code != 200 || !strings.Contains(w.Body.String(), "changed") {
		t.Fatal("refresh failed", w.Body.String())
	}
	if (*s.snapshot().Components[0].Tools)[0].Name != "yarn" {
		t.Fatal("refresh did not replace context")
	}
	if w = request(h, "GET", q); w.Code != http.StatusConflict {
		t.Fatal("stale source request accepted", w.Code)
	}
	for _, path := range []string{"../outside", "ignored.ts", "/etc/passwd"} {
		q = "/api/source?" + url.Values{"snapshot": {s.snapshot().Snapshot.Snapshot}, "path": {path}}.Encode()
		if w = request(h, "GET", q); w.Code != 404 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	for _, asset := range []string{"/", "/app.js", "/layout.js", "/reading-map.js", "/style.css", "/vendor/cytoscape.min.js", "/vendor/LICENSE.cytoscape"} {
		if w = request(h, "GET", asset); w.Code != 200 || w.Body.Len() == 0 {
			t.Fatal(asset, w.Code)
		}
	}
}

// +case=`Refresh failure or overlap never replaces the published graph`
func TestRefreshFailureAndConcurrency(t *testing.T) {
	original := &repokit.GraphSnapshot{Snapshot: repokit.SnapshotReport{Snapshot: "old"}}
	entered, release := make(chan struct{}), make(chan struct{})
	s := &server{current: original, load: func(context.Context) (*repokit.GraphSnapshot, error) {
		close(entered)
		<-release
		return nil, errors.New("capture failed")
	}}
	h := s.handler()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(h, "POST", "/api/refresh") }()
	<-entered
	if w := request(h, "POST", "/api/refresh"); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if w := request(h, "GET", "/api/graph"); w.Code != 200 || !strings.Contains(w.Body.String(), "old") {
		t.Fatal(w.Body.String())
	}
	close(release)
	if w := <-done; w.Code != 500 {
		t.Fatal(w.Code)
	}
	if s.snapshot() != original {
		t.Fatal("failed refresh changed graph")
	}
}

func TestLocalBoundaryAndBuildLimit(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:80", ":5484", "example.com:5484", "127.0.0.1:no", "127.0.0.1:65536"} {
		if ValidateAddress(addr) == nil {
			t.Fatal("accepted", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:0", "localhost:5484", "[::1]:5484"} {
		if err := ValidateAddress(addr); err != nil {
			t.Fatal(err)
		}
	}
	s := &server{current: &repokit.GraphSnapshot{}}
	h := s.handler()
	for _, tc := range []struct{ host, origin, method string }{
		{"attacker.invalid", "", "GET"}, {"localhost", "https://attacker.invalid", "GET"}, {"localhost", "", "POST"},
	} {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/refresh", nil)
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal(tc, w.Code)
		}
	}
	graph, err := repokit.Graph(context.Background(), repokit.InputRequest{Repository: repository(t)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	limitRecorded := false
	for _, d := range graph.Diagnostics {
		if d.Code == "document_limit" && d.Subject == shared.DocumentSubject {
			limitRecorded = true
		}
	}
	if graph.Documents != 1 || !graph.Snapshot.Complete || !limitRecorded {
		t.Fatalf("graph limit must not change capture completeness: %+v / %+v", graph.Snapshot, graph.Diagnostics)
	}
}

type readyWriter struct {
	once  sync.Once
	ready chan struct{}
}

func (w *readyWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "Code graph:") {
		w.once.Do(func() { close(w.ready) })
	}
	return len(p), nil
}

func TestServerShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &readyWriter{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, "127.0.0.1:0", func(context.Context) (*repokit.GraphSnapshot, error) { return &repokit.GraphSnapshot{}, nil }, writer)
	}()
	select {
	case <-writer.ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("server did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

// Module identity precedes source under a tight document budget; omitted source
// remains explicit and cannot contribute declarations to the published graph.
func TestGraphModuleDeclarationPrecedesSourceWithinDocumentLimit(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	put(t, dir, "a.go", "package app\nfunc Work() {}\n")
	put(t, dir, "go.mod", "module example.com/app\n")
	for _, limit := range []int{1, 2} {
		graph, err := repokit.Graph(context.Background(), repokit.InputRequest{Repository: dir}, limit)
		if err != nil {
			t.Fatal(err)
		}
		hasModule := false
		for _, node := range graph.Nodes {
			if node.Kind == shared.Module && node.Name == "example.com/app" {
				hasModule = true
			}
		}
		if !hasModule {
			t.Fatalf("limit %d: module=%v, nodes=%+v", limit, hasModule, graph.Nodes)
		}
		_, hasSource := graph.Sources["a.go"]
		if hasSource != (limit == 2) || graph.Documents != limit {
			t.Fatalf("limit %d: source=%v documents=%d", limit, hasSource, graph.Documents)
		}
		if limit == 1 && (len(graph.Diagnostics) == 0 || graph.Diagnostics[0].Code != "document_limit") {
			t.Fatalf("missing coverage diagnostic: %+v", graph.Diagnostics)
		}
		if len(graph.Components) != 1 || graph.Components[0].Language != "go" {
			t.Fatalf("preparation lost full context: %+v", graph.Snapshot)
		}
	}
}

// +case=Loading and refreshing the same graph preserve diagnostic evidence and full category counts.
func TestDiagnosticCategoriesOnRefresh(t *testing.T) {
	g := &repokit.GraphSnapshot{
		Diagnostics: []shared.Diagnostic{{Code: "parse_error"}},
		Remarks: cganalysis.Remarks{
			Passed:   4,
			Missed:   []shared.Diagnostic{{Code: "dynamic_call", Resolution: shared.Resolution{Status: shared.StatusDynamic}, Reason: "receiver_type_unknown"}},
			Analysis: []shared.Diagnostic{{Code: "dynamic_call", Resolution: shared.Resolution{Status: shared.StatusDynamic}}},
		},
	}
	s := &server{current: g, load: func(context.Context) (*repokit.GraphSnapshot, error) { return g, nil }}
	for method, path := range map[string]string{"GET": "/api/graph", "POST": "/api/refresh"} {
		w := request(s.handler(), method, path)
		var got struct {
			Diagnostics []Diagnostic
			Coverage    Coverage
			Remarks     struct {
				Passed           int
				Missed, Analysis []Diagnostic
			}
			Categories map[shared.DiagnosticCategory]int
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Diagnostics) != 1 || got.Diagnostics[0].Channel != Input || got.Diagnostics[0].Code != "parse_error" ||
			got.Coverage != (Coverage{Diagnostics: 1, Missed: 1, Analysis: 1}) || got.Remarks.Passed != 4 ||
			len(got.Remarks.Missed) != 1 || got.Remarks.Missed[0].Channel != Missed || got.Remarks.Missed[0].Category != shared.DiagnosticUnknown ||
			len(got.Remarks.Analysis) != 1 || got.Remarks.Analysis[0].Channel != Analysis || got.Categories[shared.DiagnosticDynamic] != 1 || got.Categories[shared.DiagnosticUnknown] != 2 || len(got.Categories) != 6 {
			t.Fatal(err, w.Body.String())
		}
	}
}
