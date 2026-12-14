package repokit

import (
	"context"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/fragments"
)

// Change retains a patch, captured before/after content and path tags.
type Change = fragments.Change
type Fragment = fragments.Fragment
type ElementCounts = fragments.ElementCounts
type ElementKind = fragments.Kind
type SourceElement = fragments.Element
type SourceSpan = fragments.Span
type DiffDiagnostic = analysis.DiffDiagnostic
type FragmentReport = analysis.FragmentReport

// SplitDiff partitions selected changes using the source retained by Diff.
func SplitDiff(ctx context.Context, input DiffReport) (FragmentReport, error) {
	result, err := analysis.SplitDiff(ctx, input)
	return result, errs.Wrap(err, "fragments.failed", "fragments.split_diff", "")
}

// SplitChange partitions captured edits using syntax, without constructing a graph.
func SplitChange(ctx context.Context, ch Change) ([]Fragment, error) {
	result, err := fragments.Split(ctx, ch)
	return result, errs.Wrap(err, "fragments.split_failed", "fragments.split", "")
}

// FragmentID is stable for the same patch and versioned source owners.
func FragmentID(f Fragment) string { return fragments.FragmentID(f) }

// ValidateFragmentEdits checks exact edit coverage.
func ValidateFragmentEdits(ch Change, fs []Fragment) error {
	return errs.Wrap(fragments.ValidateEdits(ch, fs), "fragments.invalid_edits", "fragments.validate_edits", "")
}

const (
	ElementUnknown     ElementKind = fragments.Unknown
	ElementFunction    ElementKind = fragments.Function
	ElementMethod      ElementKind = fragments.Method
	ElementClass       ElementKind = fragments.Class
	ElementStruct      ElementKind = fragments.Struct
	ElementInterface   ElementKind = fragments.Interface
	ElementImport      ElementKind = fragments.Import
	ElementExport      ElementKind = fragments.Export
	ElementType        ElementKind = fragments.Type
	ElementEnum        ElementKind = fragments.Enum
	ElementField       ElementKind = fragments.Field
	ElementProperty    ElementKind = fragments.Property
	ElementVariable    ElementKind = fragments.Variable
	ElementConstant    ElementKind = fragments.Constant
	ElementModule      ElementKind = fragments.Module
	ElementNamespace   ElementKind = fragments.Namespace
	ElementConstructor ElementKind = fragments.Constructor
	ElementRecord      ElementKind = fragments.Record
	ElementWhitespace  ElementKind = fragments.Whitespace
)
