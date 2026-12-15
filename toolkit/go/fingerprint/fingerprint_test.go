package fingerprint_test

import (
	"github.com/compforge/repokit/toolkit/go/fingerprint"
	"testing"
)

// +case=Traversal order is irrelevant. Renames, file kind, content and field boundaries are significant.
func TestDocuments(t *testing.T) {
	a := fingerprint.DocumentDigest{Path: "a", Kind: "file", Digest: "123"}
	b := fingerprint.DocumentDigest{Path: "b", Kind: "file", Digest: "456"}
	input := []fingerprint.DocumentDigest{b, a}
	got := fingerprint.Documents(input)
	if got == "" || input[0] != b || got != fingerprint.Documents([]fingerprint.DocumentDigest{a, b}) {
		t.Fatal(got, input)
	}
	for _, other := range []fingerprint.DocumentDigest{
		{Path: "c", Kind: "file", Digest: "123"},
		{Path: "a", Kind: "symlink", Digest: "123"},
		{Path: "a", Kind: "file", Digest: "456"},
		{Path: "af", Kind: "ile", Digest: "123"},
	} {
		if got == fingerprint.Documents([]fingerprint.DocumentDigest{other, b}) {
			t.Fatal(other)
		}
	}
	if fingerprint.Combine("ab", "c") == fingerprint.Combine("a", "bc") || fingerprint.Combine("a", "b") == fingerprint.Combine("b", "a") {
		t.Fatal("composition dropped field boundaries or order")
	}
}
