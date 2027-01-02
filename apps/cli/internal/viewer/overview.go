package viewer

import (
	"context"
	"fmt"
	"net/http"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// An overview stays small even when the graph has millions of relationships.
type overview struct {
	repokit.Repository
	Snapshot    repokit.SnapshotReport        `json:"snapshot"`
	State       string                        `json:"state"`
	Error       string                        `json:"error,omitempty"`
	Version     string                        `json:"version,omitempty"`
	Analysis    repokit.GraphAnalysis         `json:"analysis"`
	TypeScript  []repokit.TypeScriptReport    `json:"typeScript,omitempty"`
	Documents   int                           `json:"documents"`
	Nodes       int                           `json:"nodes"`
	Relations   int                           `json:"relations"`
	CaptureGaps int                           `json:"captureGaps"`
	Coverage    Coverage                      `json:"coverage"`
	Categories  map[cg.DiagnosticCategory]int `json:"categories,omitempty"`
}

func layout(repo repokit.Repository, snapshot repokit.SnapshotReport) overview {
	count := len(snapshot.Diagnostics)
	snapshot.Diagnostics = nil
	return overview{Repository: repo, Snapshot: snapshot, CaptureGaps: count, State: "building"}
}

// +spec=Only the first build exposes its captured layout. A refresh keeps the previous publication intact until it succeeds.
// +link=repo://docs/view.md
func (s *server) start(ctx context.Context, captured chan<- error) {
	defer close(s.initial)
	s.refresh.Lock()
	defer s.refresh.Unlock()
	announced := false
	graph, err := s.load(ctx, func(repo repokit.Repository, snapshot repokit.SnapshotReport) {
		s.mu.Lock()
		s.status = layout(repo, snapshot)
		s.mu.Unlock()
		announced = true
		captured <- nil
	})
	if !announced {
		captured <- err
	}
	if err != nil {
		s.mu.Lock()
		s.status.State = "failed"
		s.status.Error = err.Error()
		s.mu.Unlock()
		return
	}
	s.publish(graph)
}

func (s *server) publish(g *repokit.GraphSnapshot) overview {
	result := layout(g.Repository, g.Snapshot)
	result.State = "ready"
	result.Analysis, result.TypeScript = g.Analysis, g.TypeScript
	result.Documents, result.Nodes, result.Relations = g.Documents, len(g.Nodes), len(g.Relations)
	result.Coverage, result.Categories = Findings(g, nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	// External declarations may change without changing the worktree digest.
	result.Version = fmt.Sprintf("%s/%d", g.Snapshot.Snapshot, s.generation)
	s.current, s.status = g, result
	return result
}

func (s *server) summary(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("wait") && s.initial != nil {
		select {
		case <-s.initial:
		case <-r.Context().Done():
			return
		}
	}
	s.mu.RLock()
	status := s.status
	s.mu.RUnlock()
	writeJSON(w, status)
}

// Read one immutable publication per request. Do not hold the publication lock during projection or network writes.
func (s *server) published(handle func(http.ResponseWriter, *http.Request, *repokit.GraphSnapshot)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		graph, version := s.current, s.status.Version
		s.mu.RUnlock()
		if graph == nil {
			http.Error(w, "graph unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Query().Get("version") != version {
			http.Error(w, "Snapshot changed. Reload this page.", http.StatusConflict)
			return
		}
		handle(w, r, graph)
	}
}
