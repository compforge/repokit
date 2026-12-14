package fragments

import (
	"encoding/json"
	"strings"
)

// ElementCounts describes changed source elements, separately for each version.
// Missing map entries read as zero; an element changed on both sides is not
// counted twice in one map. Unknown/whitespace count unowned fragments.
type ElementCounts struct {
	Before map[Kind]int `json:"before"`
	After  map[Kind]int `json:"after"`
}

// Only reports whether every counted element has one of the requested kinds.
// Empty counts do not prove an import-only (or any other kind-only) target.
func (c ElementCounts) Only(kinds ...Kind) bool {
	found := false
	for _, counts := range []map[Kind]int{c.Before, c.After} {
		for kind, n := range counts {
			if n == 0 {
				continue
			}
			found = true
			allowed := false
			for _, k := range kinds {
				if k == kind {
					allowed = true
					break
				}
			}
			if !allowed {
				return false
			}
		}
	}
	return found
}

// Counts classifies the edited elements on both sides of this fragment.
func (f Fragment) Counts() ElementCounts {
	c := ElementCounts{Before: map[Kind]int{}, After: map[Kind]int{}}
	for side, elements := range [][]Element{f.Before, f.After} {
		counts := c.After
		if side == 0 {
			counts = c.Before
		}
		seen := map[string]bool{}
		for _, e := range elements {
			key := elementID(e)
			if !seen[key] {
				counts[e.Kind]++
				seen[key] = true
			}
		}
		if len(elements) > 0 {
			continue
		}
		metadata := side == 1 && len(f.Before) == 0 && len(ParseHunks(f.Diff)) == 0
		if metadata || len(f.ChangedSpans(side == 0)) > 0 {
			kind := Unknown
			if blankOnly(f) {
				kind = Whitespace
			}
			counts[kind]++
		}
	}
	return c
}

func (f Fragment) MarshalJSON() ([]byte, error) {
	type fields Fragment
	return json.Marshal(struct {
		fields
		Counts ElementCounts `json:"counts"`
	}{fields(f), f.Counts()})
}

func blankOnly(f Fragment) bool {
	changed := false
	for _, h := range ParseHunks(f.Diff) {
		for _, l := range h.Lines {
			if l.Type == HunkContext {
				continue
			}
			changed = true
			if strings.TrimSpace(l.Content) != "" {
				return false
			}
		}
	}
	return changed
}
