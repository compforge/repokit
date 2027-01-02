package viewer

import (
	"net/http"
	"strconv"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

const pageSize = 100

type page struct {
	Total  int   `json:"total"`
	Offset int   `json:"offset"`
	Limit  int   `json:"limit"`
	Items  []any `json:"items"`
}

// +spec=Apply search and channel filters before paging. Capture gaps have no graph category.
// +link=repo://docs/view.md
func diagnosticPage(w http.ResponseWriter, r *http.Request, g *repokit.GraphSnapshot) {
	q := r.URL.Query()
	channel, category, search := q.Get("channel"), cg.DiagnosticCategory(q.Get("category")), strings.ToLower(q.Get("q"))
	switch channel {
	case Input, Missed, Analysis, "all":
	default:
		http.Error(w, "invalid channel", http.StatusBadRequest)
		return
	}
	p := page{Limit: pageSize, Items: []any{}}
	if q.Has("offset") {
		offset, err := strconv.Atoi(q.Get("offset"))
		if err != nil || offset < 0 {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
		p.Offset = offset
	}
	matches := func(fields ...string) bool {
		if search == "" {
			return true
		}
		for _, field := range fields {
			if strings.Contains(strings.ToLower(field), search) {
				return true
			}
		}
		return false
	}
	take := func() bool {
		p.Total++
		return p.Total > p.Offset && len(p.Items) < pageSize
	}
	if channel == "all" || channel == Input {
		for _, d := range g.Snapshot.Diagnostics {
			if matches(d.Path, d.Code, d.Reason, d.Message) && take() {
				p.Items = append(p.Items, d)
			}
		}
	}
	scan := func(kind string, records []cg.Diagnostic) {
		if channel != "all" && channel != kind {
			return
		}
		for i := range records {
			if i%1024 == 0 && r.Context().Err() != nil {
				return
			}
			d := &records[i]
			if category != "" && category != d.Category() {
				continue
			}
			if matches(d.Location.Path, d.Code, d.Reason, d.ImportFailure, d.Message) && take() {
				p.Items = append(p.Items, Diagnostic{Diagnostic: *d, Channel: kind, Category: d.Category()})
			}
		}
	}
	scan(Input, g.Diagnostics)
	scan(Missed, g.Remarks.Missed)
	scan(Analysis, g.Remarks.Analysis)
	writeJSON(w, p)
}
