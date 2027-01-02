// Package viewer serves a read-only code graph and its captured source bytes.
package viewer

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go"
)

//go:embed static
var assets embed.FS

// Diagnostic preserves the CodeGraph channel independently of cause.
type Diagnostic struct {
	cg.Diagnostic
	Channel  string                `json:"channel"`
	Category cg.DiagnosticCategory `json:"category"`
}

const (
	Input    = "diagnostic"
	Missed   = "missed"
	Analysis = "analysis"
)

// Coverage summarizes an explicit batch. It has no session goal or remaining queue.
type Coverage struct {
	Diagnostics int `json:"diagnostics"`
	Missed      int `json:"missed"`
	Analysis    int `json:"analysis"`
}

// +spec=Both the page and the sampled CLI report count all channels before filtering.
// +link=repo://docs/view.md
func Findings(g *repokit.GraphSnapshot, visit func(Diagnostic)) (Coverage, map[cg.DiagnosticCategory]int) {
	counts := Coverage{Diagnostics: len(g.Diagnostics), Missed: len(g.Remarks.Missed), Analysis: len(g.Remarks.Analysis)}
	categories := (cganalysis.GraphReport{}).DiagnosticCounts()
	emit := func(channel string, records []cg.Diagnostic) {
		for _, d := range records {
			category := d.Category()
			categories[category]++
			if visit != nil {
				visit(Diagnostic{Diagnostic: d, Channel: channel, Category: category})
			}
		}
	}
	emit(Input, g.Diagnostics)
	emit(Missed, g.Remarks.Missed)
	emit(Analysis, g.Remarks.Analysis)
	return counts, categories
}

type OnCapture = func(repokit.Repository, repokit.SnapshotReport)
type Loader func(context.Context, OnCapture) (*repokit.GraphSnapshot, error)

type server struct {
	mu         sync.RWMutex
	refresh    sync.Mutex
	current    *repokit.GraphSnapshot
	status     overview
	generation uint64
	initial    chan struct{}
	load       Loader
}

func ValidateAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --addr: %w", err)
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("--addr must use localhost or a loopback IP")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("--addr port must be between 0 and 65535")
	}
	return nil
}

// Run owns the listener until cancellation. Build deadlines belong to Loader,
// so the ordinary CLI timeout never expires a healthy browsing session.
func Run(ctx context.Context, addr string, load Loader, out io.Writer) error {
	if err := ValidateAddress(addr); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(ctx)
	s := &server{load: load, initial: make(chan struct{})}
	captured := make(chan error, 1)
	go s.start(ctx, captured)
	defer func() { cancel(); <-s.initial }()
	select {
	case err := <-captured:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	if _, err := fmt.Fprintf(out, "Code graph: http://%s\nPress Ctrl+C to stop.\n", listener.Addr()); err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	initial := s.initial
	for {
		select {
		case <-initial:
			initial = nil
			s.mu.RLock()
			status := s.status
			s.mu.RUnlock()
			if status.Error != "" {
				fmt.Fprintln(out, "Analysis failed.", status.Error)
			} else {
				fmt.Fprintf(out, "%s · %d/%d documents · %d nodes · %d relations · %d diagnostics\n", status.Analysis.Level, status.Documents, status.Analysis.Candidates, status.Nodes, status.Relations, status.Coverage.Diagnostics+status.CaptureGaps)
			}
		case <-ctx.Done():
			shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if err := srv.Shutdown(shutdown); err != nil {
				_ = srv.Close()
			}
			<-served
			return nil
		case err := <-served:
			return err
		}
	}
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	} // Embedded directory is a build-time invariant.
	mux.Handle("GET /", http.FileServer(http.FS(static)))
	mux.HandleFunc("GET /api/summary", s.summary)
	mux.HandleFunc("GET /api/graph", s.published(graphView))
	mux.HandleFunc("POST /api/evidence", s.published(evidence))
	mux.HandleFunc("GET /api/diagnostics", s.published(diagnosticPage))
	mux.HandleFunc("GET /api/source", s.published(source))
	mux.HandleFunc("POST /api/refresh", s.reload)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "local host required", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "same origin required", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// +spec=`Refreshing publishes a whole new snapshot; failed refreshes retain the old graph`
func (s *server) reload(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Repocli-View") != "1" {
		http.Error(w, "viewer request required", http.StatusForbidden)
		return
	}
	if !s.refresh.TryLock() {
		http.Error(w, "refresh already running", http.StatusConflict)
		return
	}
	defer s.refresh.Unlock()
	next, err := s.load(r.Context(), nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.publish(next))
}

func source(w http.ResponseWriter, r *http.Request, snapshot *repokit.GraphSnapshot) {
	path := r.URL.Query().Get("path")
	data, ok := snapshot.Sources[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	lines := strings.Split(string(data), "\n")
	from := 1
	if value := r.URL.Query().Get("from"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > len(lines) {
			http.Error(w, "invalid source line", http.StatusBadRequest)
			return
		}
		from = n
	}
	to := min(len(lines), from+399)
	writeJSON(w, struct {
		Path  string   `json:"path"`
		From  int      `json:"from"`
		Lines []string `json:"lines"`
		Total int      `json:"total"`
	}{path, from, lines[from-1 : to], len(lines)})
}
