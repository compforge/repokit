package action

import (
	"github.com/compforge/repokit/toolkit/go/fingerprint"
	"testing"
)

type sourceOnly struct{ command }

func (sourceOnly) Fingerprint(in Input) (fingerprint.Fingerprint, error) {
	return fingerprint.Bytes([]byte(in.Materials["a"].Digest)), nil
}

// +case=Different actions can choose different current materials. Execution parameters bind even custom policies.
func TestFingerprintPolicy(t *testing.T) {
	in := Input{Spec: CheckSpec{Check: "lint", InputFiles: []string{"a", "b"}, Scope: "full"}, Materials: map[string]Material{
		"a": {Kind: "file", Digest: "A"}, "b": {Kind: "file", Digest: "B"},
	}}
	key := func(a Action) fingerprint.Fingerprint {
		fp, err := Identify(a, in)
		if err != nil || fp == "" {
			t.Fatal(fp, err)
		}
		return fp
	}
	lint := Resolve("lint")
	all, custom := key(lint), key(sourceOnly{})
	in.Materials["b"] = Material{Kind: "file", Digest: "changed"}
	if key(lint) == all || key(sourceOnly{}) != custom {
		t.Fatal("policy ignored")
	}
	in.Spec.Scope = "focused"
	if key(sourceOnly{}) == custom {
		t.Fatal("scope ignored")
	}
	delete(in.Materials, "a")
	if fp, err := Identify(lint, in); fp != "" || err == nil {
		t.Fatal(fp, err)
	}
	for _, check := range []string{"format", "build"} {
		if fp, err := Identify(Resolve(check), in); fp != "" || err != nil {
			t.Fatal(check, fp, err)
		}
	}
}
