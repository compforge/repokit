package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/apps/cli/internal/viewer"
	"github.com/compforge/repokit/toolkit/go"
)

type viewReport struct {
	Analysis       repokit.GraphAnalysis         `json:"analysis"`
	TypeScript     []repokit.TypeScriptReport    `json:"typeScript,omitempty"`
	Snapshot       repokit.SnapshotReport        `json:"snapshot"`
	Documents      int                           `json:"documents"`
	DocumentPairs  int                           `json:"documentPairs"`
	DirectoryPairs int                           `json:"directoryPairs"`
	CrossFileCalls int                           `json:"crossFileCalls"`
	Coverage       viewer.Coverage               `json:"coverage"`
	DynamicCalls   int                           `json:"dynamicCalls"`
	Counts         map[string]int                `json:"counts"`
	Reasons        map[string]map[string]int     `json:"reasons"`
	Code           string                        `json:"code,omitempty"`
	Matched        int                           `json:"matched"`
	Categories     map[cg.DiagnosticCategory]int `json:"categories"`
	Category       cg.DiagnosticCategory         `json:"category,omitempty"`
	Diagnostics    []viewer.Diagnostic           `json:"diagnostics"`
}

// +spec=Sampling affects graph diagnostic details only. Keep capture gaps and full graph counts visible.
// +link=repo://docs/view.md
func summarizeView(g *repokit.GraphSnapshot, code string, category cg.DiagnosticCategory, limit int) viewReport {
	r := viewReport{
		Analysis: g.Analysis, TypeScript: g.TypeScript, Snapshot: g.Snapshot, Documents: g.Documents,
		Counts: map[string]int{}, Reasons: map[string]map[string]int{},
		Code: code, Category: category, Diagnostics: []viewer.Diagnostic{},
	}
	for range g.Graph.Documents().Relations(cg.DependsOn) {
		r.DocumentPairs++
	}
	for range g.Graph.Directories().Relations(cg.DependsOn) {
		r.DirectoryPairs++
	}
	// A call site can belong to a module rather than a located declaration.
	for e := range g.Graph.View().Relations(cg.Calls) {
		if e.Location.Path == "" {
			continue
		}
		target, ok := g.Graph.Node(e.Target)
		if ok && target.Location != nil && target.Location.Path != "" && target.Location.Path != e.Location.Path {
			r.CrossFileCalls++
		}
	}
	r.Coverage, r.Categories = viewer.Findings(g, func(d viewer.Diagnostic) {
		r.Counts[d.Code]++
		if d.Reason != "" {
			if r.Reasons[d.Code] == nil {
				r.Reasons[d.Code] = map[string]int{}
			}
			r.Reasons[d.Code][d.Reason]++
		}
		if code != "" && code != d.Code || category != "" && category != d.Category {
			return
		}
		if code == "" && category == "" && d.Channel == viewer.Analysis {
			return
		}
		r.Matched++
		if limit == 0 || len(r.Diagnostics) < limit {
			r.Diagnostics = append(r.Diagnostics, d)
		}
	})
	r.DynamicCalls = r.Counts["dynamic_call"]
	return r
}

func (r viewReport) summary() string {
	return fmt.Sprintf("%d documents · %d graph diagnostics · %d unresolved bindings · %d analysis boundaries · %d capture gaps", r.Documents, r.Coverage.Diagnostics, r.Coverage.Missed, r.Coverage.Analysis, len(r.Snapshot.Diagnostics))
}

func writeViewReport(out io.Writer, r viewReport, asJSON bool) error {
	if asJSON {
		return cmdutil.JSON(out, r)
	}
	cmdutil.Record(out, r)
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s captureComplete=%t\n", r.summary(), r.Snapshot.Snapshot, r.Snapshot.Complete)
	a := r.Analysis
	fmt.Fprintf(&text, "Analysis %s · documents %d/%d (limit %d)\n", a.Level, r.Documents, a.Candidates, a.MaxDocuments)
	if len(a.Components) > 0 {
		fmt.Fprintf(&text, "Components %s\n", strings.Join(a.Components, ", "))
	}
	if a.Level == cganalysis.O0 {
		fmt.Fprintln(&text, "Declarations only. Dependency analysis was not requested.")
	} else {
		fmt.Fprintf(&text, "Document pairs: %d · Directory pairs: %d · Cross-file calls: %d\n", r.DocumentPairs, r.DirectoryPairs, r.CrossFileCalls)
	}
	for _, t := range r.TypeScript {
		if t.Skipped != "" {
			fmt.Fprintf(&text, "TypeScript %s skipped (%s)\n", t.Bin, t.Skipped)
		} else {
			fmt.Fprintf(&text, "TypeScript %s · %d packages (%d from Bun cache) · %d files (%d reused)\n", t.Bin, t.Packages, t.BunPackages, t.Files, t.ReusedFiles)
		}
	}
	for _, d := range r.Snapshot.Diagnostics {
		fmt.Fprintf(&text, "  capture %s %s %q\n", d.Code, d.Path, d.Message)
	}
	fmt.Fprint(&text, "Categories (all graph entries)")
	for _, category := range slices.Sorted(maps.Keys(r.Categories)) {
		fmt.Fprintf(&text, "  %s=%d", category, r.Categories[category])
	}
	text.WriteByte('\n')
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
	if r.Category != "" {
		fmt.Fprintf(&text, " (category=%s)", r.Category)
	}
	text.WriteByte('\n')
	for _, d := range r.Diagnostics {
		fmt.Fprintf(&text, "  %s:%d:%d  %s  %q", d.Location.Path, d.Location.Line, d.Location.Column, d.Code, d.Message)
		fmt.Fprintf(&text, " [%s · %s]", d.Channel, d.Category)
		if d.ImportFailure != "" {
			fmt.Fprintf(&text, " import=%s", d.ImportFailure)
		}
		if d.Reason != "" {
			fmt.Fprintf(&text, " (%s)", d.Reason)
		}
		text.WriteByte('\n')
	}
	_, err := io.WriteString(out, text.String())
	return err
}
