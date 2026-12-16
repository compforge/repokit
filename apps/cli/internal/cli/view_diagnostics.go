package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go"
)

type viewReport struct {
	Snapshot         repokit.SnapshotReport    `json:"snapshot"`
	Documents        int                       `json:"documents"`
	DocumentPairs    int                       `json:"documentPairs"`
	DirectoryPairs   int                       `json:"directoryPairs"`
	CrossFileCalls   int                       `json:"crossFileCalls"`
	GraphDiagnostics int                       `json:"graphDiagnostics"`
	DynamicCalls     int                       `json:"dynamicCalls"`
	Counts           map[string]int            `json:"counts"`
	Reasons          map[string]map[string]int `json:"reasons"`
	Code             string                    `json:"code,omitempty"`
	Matched          int                       `json:"matched"`
	Diagnostics      []cg.Diagnostic           `json:"diagnostics"`
}

// +spec=Sampling affects graph diagnostic details only. Keep capture gaps and full graph counts visible.
// +link=repo://docs/view.md
func summarizeView(g *repokit.GraphSnapshot, code string, limit int) viewReport {
	r := viewReport{
		Snapshot: g.Snapshot, Documents: g.Documents,
		DocumentPairs: len(g.DocumentDependencies), DirectoryPairs: len(g.DirectoryDependencies),
		Counts: map[string]int{}, Reasons: map[string]map[string]int{},
		Code: code, Diagnostics: []cg.Diagnostic{},
	}
	// A call site can belong to a module rather than a located declaration.
	paths := make(map[string]string, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.Location != nil {
			paths[n.ID] = n.Location.Path
		}
	}
	for _, e := range g.Relations {
		if e.Kind == cg.Calls && e.Location.Path != "" {
			if target := paths[e.Target]; target != "" && target != e.Location.Path {
				r.CrossFileCalls++
			}
		}
	}
	for _, d := range g.Diagnostics {
		r.Counts[d.Code]++
		if d.Reason != "" {
			if r.Reasons[d.Code] == nil {
				r.Reasons[d.Code] = map[string]int{}
			}
			r.Reasons[d.Code][d.Reason]++
		}
		if (code != "" && code != d.Code) || (code == "" && d.Code == "dynamic_call") {
			continue
		}
		r.Matched++
		if limit == 0 || len(r.Diagnostics) < limit {
			r.Diagnostics = append(r.Diagnostics, d)
		}
	}
	r.DynamicCalls = r.Counts["dynamic_call"]
	r.GraphDiagnostics = len(g.Diagnostics) - r.DynamicCalls
	return r
}

func (r viewReport) summary() string {
	return fmt.Sprintf("%d documents · %d graph diagnostics · %d dynamic calls · %d capture gaps", r.Documents, r.GraphDiagnostics, r.DynamicCalls, len(r.Snapshot.Diagnostics))
}

func writeViewReport(out io.Writer, r viewReport, asJSON bool) error {
	if asJSON {
		return cmdutil.JSON(out, r)
	}
	cmdutil.Record(out, r)
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s captureComplete=%t\n", r.summary(), r.Snapshot.Snapshot, r.Snapshot.Complete)
	fmt.Fprintf(&text, "Document pairs: %d · Directory pairs: %d · Cross-file calls: %d\n", r.DocumentPairs, r.DirectoryPairs, r.CrossFileCalls)
	for _, d := range r.Snapshot.Diagnostics {
		fmt.Fprintf(&text, "  capture %s %s %q\n", d.Code, d.Path, d.Message)
	}
	for _, code := range slices.Sorted(maps.Keys(r.Counts)) {
		fmt.Fprintf(&text, "  %6d  %s", r.Counts[code], code)
		for _, reason := range slices.Sorted(maps.Keys(r.Reasons[code])) {
			fmt.Fprintf(&text, "  %s=%d", reason, r.Reasons[code][reason])
		}
		text.WriteByte('\n')
	}
	fmt.Fprintf(&text, "Showing %d of %d matching diagnostics", len(r.Diagnostics), r.Matched)
	if r.Code != "" {
		fmt.Fprintf(&text, " (%s)", r.Code)
	}
	text.WriteByte('\n')
	for _, d := range r.Diagnostics {
		fmt.Fprintf(&text, "  %s:%d:%d  %s  %q", d.Location.Path, d.Location.Line, d.Location.Column, d.Code, d.Message)
		if d.Reason != "" {
			fmt.Fprintf(&text, " (%s)", d.Reason)
		}
		text.WriteByte('\n')
	}
	_, err := io.WriteString(out, text.String())
	return err
}
