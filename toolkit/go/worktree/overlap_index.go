package worktree

import (
	"slices"

	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/impact"
)

type overlapIndex struct {
	snapshot string
	complete bool
	files    map[string]*fileEdits
	affected []impact.FileImpact
}

type fileEdits struct {
	ranges  []BaseRange
	symbols map[string]bool
}

func indexOverlap(report analysis.Report) *overlapIndex {
	index := &overlapIndex{snapshot: report.Snapshot, complete: report.Complete, files: map[string]*fileEdits{}, affected: report.AffectedFiles}
	file := func(path string) *fileEdits {
		if index.files[path] == nil {
			index.files[path] = &fileEdits{symbols: map[string]bool{}}
		}
		return index.files[path]
	}
	for _, c := range report.Changes {
		after := file(c.Path)
		before := after
		if c.Status == "renamed" && c.OldPath != "" {
			before = file(c.OldPath)
		}
		for _, h := range c.Hunks {
			if !c.Binary {
				before.ranges = append(before.ranges, BaseRange{Start: h.Old.Start, Count: h.Old.Count})
			}
		}
		before.addSymbols(c.Before)
		after.addSymbols(c.After)
	}
	return index
}

func (f *fileEdits) addSymbols(symbols []codegraph.Symbol) {
	for _, symbol := range symbols {
		if symbol.QualifiedName != "" {
			f.symbols[symbol.QualifiedName] = true
		}
	}
}

func (pair *OverlapPair) compare(a, b *overlapIndex) {
	pair.LeftSnapshot, pair.RightSnapshot = a.snapshot, b.snapshot
	pair.Complete = a.complete && b.complete
	var paths []string
	for path := range a.files {
		if b.files[path] != nil {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		left, right := a.files[path], b.files[path]
		file := FileOverlap{Path: path, Hunks: intersectRanges(left.ranges, right.ranges)}
		for symbol := range left.symbols {
			if right.symbols[symbol] {
				file.Symbols = append(file.Symbols, symbol)
			}
		}
		slices.Sort(file.Symbols)
		pair.Files = append(pair.Files, file)
	}
	pair.addDependencies(pair.Left, a, b)
	pair.addDependencies(pair.Right, b, a)
}

// +why=Both sides use old coordinates so inserting lines above an edit cannot move the shared range.
func intersectRanges(left, right []BaseRange) []BaseRange {
	var shared []BaseRange
	for len(left) > 0 && len(right) > 0 {
		a, b := left[0], right[0]
		endA, endB := a.Start+a.Count, b.Start+b.Count
		start, end := max(a.Start, b.Start), min(endA, endB)
		if start < end || (a.Count == 0 && a == b) {
			shared = append(shared, BaseRange{Start: start, Count: end - start})
		}
		if endA <= endB {
			left = left[1:]
		}
		if endB <= endA {
			right = right[1:]
		}
	}
	return shared
}

func (pair *OverlapPair) addDependencies(from string, src, dst *overlapIndex) {
	for _, file := range src.affected {
		// Impact includes the seed itself, which is already covered by the path comparison.
		if file.Distance == 0 || file.Path == file.Seed.Path || dst.files[file.Path] == nil {
			continue
		}
		pair.Dependencies = append(pair.Dependencies, DependencyOverlap{
			From: from, Source: file.Seed.Path, Affected: file.Path, Version: file.Version,
			Confidence: string(file.Confidence), DependencyPath: file.DependencyPath,
		})
	}
}
