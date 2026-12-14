// Package fragments splits captured edits by versioned source ownership.
package fragments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Span is a one-based inclusive source range.
type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Fragment owns edits exactly once.
// Before and After may contain different kinds or several owners of a replacement.
type Fragment struct {
	BeforeRef  string    `json:"before_ref,omitempty"`
	AfterRef   string    `json:"after_ref,omitempty"`
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	OldPath    string    `json:"old_path,omitempty"`
	Before     []Element `json:"before,omitempty"`
	After      []Element `json:"after,omitempty"`
	Gaps       []string  `json:"gaps,omitempty"`
	Symbols    []string  `json:"symbols,omitempty"`
	Diff       string    `json:"diff"`
	Status     string    `json:"status,omitempty"`
	Insertions int64     `json:"insertions"`
	Deletions  int64     `json:"deletions"`
}

// Split uses captured source syntax only.
func Split(ctx context.Context, ch Change) ([]Fragment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var old, next []Element
	var gaps []string
	parse := func(side, path, content string) []Element {
		elements, issues := sourceElements(ctx, path, content)
		for _, issue := range issues {
			gaps = append(gaps, side+": "+issue)
		}
		return elements
	}
	if !ch.IsBinary {
		if !ch.IsNew {
			if ch.OldContentKnown {
				old = parse("before", ch.OldPath, ch.OldFileContent)
			} else {
				gaps = append(gaps, "before: source unavailable")
			}
		}
		if !ch.IsDeleted {
			if !ch.NewContentMissing {
				next = parse("after", ch.NewPath, ch.NewFileContent)
			} else {
				gaps = append(gaps, "after: source unavailable")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fs := splitChange(ch, old, next, gaps)
	if err := ValidateEdits(ch, fs); err != nil {
		return nil, err
	}
	for i := range fs {
		fs[i].BeforeRef = ch.BeforeRef
		fs[i].AfterRef = ch.AfterRef
		fs[i].ID = FragmentID(fs[i])
	}
	return fs, nil
}

func stableID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return prefix + "-" + hex.EncodeToString(sum[:])[:12]
}

func (f Fragment) ChangedSpans(before bool) []Span {
	var out []Span
	for _, h := range ParseHunks(f.Diff) {
		old, next := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			if before && l.Type == HunkDeleted {
				out = append(out, Span{old, old})
			}
			if !before && l.Type == HunkAdded {
				out = append(out, Span{next, next})
			}
			if l.Type != HunkAdded {
				old++
			}
			if l.Type != HunkDeleted {
				next++
			}
		}
	}
	return out
}

func ValidateEdits(ch Change, fragments []Fragment) error {
	counts := func(text string) map[string]int {
		out := map[string]int{}
		for _, h := range ParseHunks(text) {
			old, next := h.OldStart, h.NewStart
			for _, l := range h.Lines {
				if l.Type == HunkAdded {
					out[fmt.Sprintf("+%d:%s", next, l.Content)]++
					next++
				} else if l.Type == HunkDeleted {
					out[fmt.Sprintf("-%d:%s", old, l.Content)]++
					old++
				} else {
					old++
					next++
				}
			}
		}
		return out
	}
	want, got := counts(ch.Diff), map[string]int{}
	for _, f := range fragments {
		for k, n := range counts(f.Diff) {
			got[k] += n
		}
	}
	if len(want) != len(got) {
		return fmt.Errorf("fragment coverage mismatch for %s", ch.Path())
	}
	for k, n := range want {
		if got[k] != n {
			return fmt.Errorf("fragment coverage mismatch for %s at %s", ch.Path(), k)
		}
	}
	return nil
}
