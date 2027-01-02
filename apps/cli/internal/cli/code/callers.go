package code

import (
	"context"
	"fmt"
	"io"
	"strings"

	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/spf13/cobra"
)

const callHelp = "Use the results as a guide. Static analysis may miss callers or report calls to the wrong declaration."

func newCallersCommand(opts *codeOptions) *cobra.Command {
	return symbolCommand(opts, "callers", "List incoming static call sites for a declaration", callHelp, "callable", func(ctx context.Context, w io.Writer, req repokit.SymbolPosition) error {
		report, err := repokit.FindCallers(ctx, req)
		err = annotateCallLookup(w, req.Path, report.Diagnostics, err)
		return deliverLookup(w, opts.JSON, report, report.Snapshot.Snapshot, err, writeCallers)
	})
}

func writeCallers(w io.Writer, report repokit.CallersReport) error {
	loc := report.Target.NameLocation
	if _, err := fmt.Fprintf(w, "%s (%s:%d:%d) — %d static call site(s)\n", report.Target.QualifiedName, loc.Path, loc.Line, loc.Column, len(report.Callers)); err != nil {
		return err
	}
	for _, s := range report.Callers {
		loc := s.Call.Location
		name := s.Caller.QualifiedName
		if name == "" {
			name = s.Caller.Name
		}
		if _, err := fmt.Fprintf(w, "  %s  %s:%d:%d  [%s]\n", name, loc.Path, loc.Line, loc.Column, s.Call.Confidence); err != nil {
			return err
		}
	}
	return writeCoverage(w, report.Snapshot.Complete, len(report.Diagnostics), report.Coverage)
}

func writeCoverage(w io.Writer, complete bool, diagnostics int, coverage *cganalysis.Coverage) error {
	var details []string
	if !complete || diagnostics > 0 {
		details = append(details, fmt.Sprintf("Capture complete=%t · %d graph diagnostic(s)", complete, diagnostics))
	}
	if coverage != nil {
		if coverage.Missed > 0 {
			scope := "in the selected declaration"
			if coverage.Goal == cganalysis.Callers {
				scope = "across analyzed documents"
			}
			details = append(details, fmt.Sprintf("%d unresolved call(s) %s", coverage.Missed, scope))
		}
		if coverage.Dynamic+coverage.External > 0 {
			details = append(details, fmt.Sprintf("%d dynamic, %d external call remark(s)", coverage.Dynamic, coverage.External))
		}
		if coverage.DeferredImports > 0 {
			details = append(details, fmt.Sprintf("%d deferred import(s)", coverage.DeferredImports))
		}
	}
	if len(details) == 0 {
		return nil
	}
	_, err := fmt.Fprintf(w, "%s. See --json for coverage details.\n", strings.Join(details, " · "))
	return err
}
