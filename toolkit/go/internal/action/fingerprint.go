package action

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/compforge/repokit/toolkit/go/fingerprint"
)

// DocumentFingerprinter is the shared lint/test material policy.
// +spec=Use every current declared material, including unchanged dependencies. Diff and baseline never enter the key.
// +link=repo://docs/validation.md
type DocumentFingerprinter struct{}

func (DocumentFingerprinter) Fingerprint(in Input) (fingerprint.Fingerprint, error) {
	docs := make([]fingerprint.DocumentDigest, 0, len(in.Spec.InputFiles))
	for _, name := range in.Spec.InputFiles {
		m, ok := in.Materials[name]
		if !ok || m.Digest == "" {
			return "", fmt.Errorf("missing material digest for %q", name)
		}
		if m.Version && !slices.Contains(in.Spec.ExplicitVersions, name) {
			continue
		}
		docs = append(docs, fingerprint.DocumentDigest{Path: name, Kind: m.Kind, Digest: m.Digest})
	}
	return fingerprint.Documents(docs), nil
}

// Identify binds the Action-specific digest to the frozen invocation. History
// partitions the key by checkout, Component and Action. Force only affects lookup.
func Identify(a Action, in Input) (fingerprint.Fingerprint, error) {
	reusable, ok := a.(ReusableAction)
	if !ok {
		return "", nil
	}
	materials, err := reusable.Fingerprint(in)
	if err != nil {
		return "", err
	}
	if materials == "" {
		return "", errors.New("empty material fingerprint")
	}
	s := in.Spec
	// A fixed schema and JSON's sorted map keys keep receipts deterministic.
	params, err := json.Marshal(struct {
		Version                   int
		Check, Scope, Environment string
		Command, Files, Symbols   []string
		Components                []string `json:",omitempty"`
		Paths                     []string `json:",omitempty"`
		Witnesses, DepotWitnesses map[string]string
	}{s.InputVersion, s.Check, s.Scope, s.Environment, s.Command, s.Files, s.Symbols,
		s.Inputs.Components, s.Inputs.Paths, s.Witnesses, s.DepotWitnesses})
	if err != nil {
		return "", err
	}
	return fingerprint.Combine(fingerprint.Bytes(params), materials), nil
}
