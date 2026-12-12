package validation

import (
	"go/token"
	"path"
	"slices"
	"strings"

	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/impact"
)

// +spec=Only selected files can receive symbol hints. A file without complete evidence retains its whole scope.
// +link=repo://docs/validation.md#测试选择与耗时
func testSymbols(report *analysis.Report, root string, files []string) []string {
	changes := make(map[string]impact.FileChange)
	for _, change := range report.Changes {
		changes[change.Path] = change
	}
	matches := make(map[string][]impact.TestMatch)
	for _, match := range report.TestSelection.Reasons {
		matches[match.TestFile] = append(matches[match.TestFile], match)
	}
	var hints []string
	for _, file := range files {
		if !strings.HasSuffix(file, "_test.go") {
			continue
		}
		name := path.Join(root, file)
		symbols := fileSymbols(changes[name], matches[name])
		if len(symbols) == 0 {
			// Distinguish unknown impact from an explicit file-only request.
			hints = append(hints, file+":")
		}
		for _, symbol := range symbols {
			hints = append(hints, file+":"+symbol)
		}
	}
	slices.Sort(hints)
	return slices.Compact(hints)
}

func fileSymbols(change impact.FileChange, matches []impact.TestMatch) []string {
	var names []string
	for _, match := range matches {
		switch {
		case match.Kind == "changed_test":
			if len(change.After) == 0 {
				return nil
			}
			// A separate edit outside known functions can change shared setup.
			for _, h := range change.Hunks {
				if h.New.Count > 0 && !slices.ContainsFunc(change.After, func(s codegraph.Symbol) bool {
					return h.New.Start <= s.EndLine && h.New.Start+h.New.Count > s.StartLine
				}) {
					return nil
				}
			}
			for _, symbols := range [][]codegraph.Symbol{change.Before, change.After} {
				for _, symbol := range symbols {
					if symbol.Kind != "function" {
						return nil
					}
					names = append(names, symbol.QualifiedName)
				}
			}
		case match.Relation != nil:
			name, ok := strings.CutPrefix(match.Relation.From, codegraph.SymbolID(match.TestFile, ""))
			if !ok {
				return nil
			}
			names = append(names, name)
		default:
			return nil
		}
	}
	for i, name := range names {
		// Anonymous Go functions belong to their enclosing declaration.
		for strings.HasSuffix(name, ".func") {
			name = strings.TrimSuffix(name, ".func")
		}
		if !token.IsIdentifier(name) {
			return nil
		}
		names[i] = name
	}
	return names
}
