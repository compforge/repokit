package validation

import (
	"testing"

	"github.com/compforge/repokit/toolkit/go/internal/action"
)

// +case=An input contract bump changes the key even for identical current materials.
func TestReuseRequiresMatchingInputContract(t *testing.T) {
	spec := CheckSpec{InputVersion: 5, Check: "test", Scope: "full"}
	a := action.Resolve(spec.Check)
	current, err := action.Identify(a, action.Input{Spec: spec})
	if err != nil || current == "" {
		t.Fatal(current, err)
	}
	old := spec
	old.InputVersion--
	previous, err := action.Identify(a, action.Input{Spec: old})
	if err != nil || current == previous || missReason(old, spec) != "check input contract changed" {
		t.Fatal(previous, err)
	}
}
