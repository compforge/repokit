// Package action runs frozen Component Actions. Makefile target resolution lives in makefile.go.
// The caller resolves repository changes and owns evidence publication.
package action

import (
	"context"
	"time"

	"github.com/compforge/repokit/toolkit/go/fingerprint"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// Action receives frozen parameters and the current materials, independent of how they were selected.
type Action interface {
	Run(context.Context, Input) Result
}

// ReusableAction opts into history by defining equivalence of its current dependencies.
type ReusableAction interface {
	Action
	fingerprint.Fingerprinter[Input]
}

type Material struct {
	Kind    string `json:"kind"`
	Digest  string `json:"digest"`
	Version bool   `json:"version,omitempty"`
}

type Input struct {
	Spec        CheckSpec
	Materials   map[string]Material // shared read-only snapshot, scoped by Spec.InputFiles
	Checkout    string
	Component   string
	Environment []string
	onStart     func() string
}

type command struct{}
type reusableCommand struct {
	command
	DocumentFingerprinter
}

// Resolve selects the implementation and its optional material policy.
func Resolve(check string) Action {
	switch check {
	case "lint", "test":
		return reusableCommand{}
	default:
		return command{}
	}
}

// CheckSpec freezes one Component Action invocation. Decision controls execution.
// Scope is full or focused only when selected. The executor does not rediscover targets or select files.
type CheckSpec struct {
	Fingerprint         fingerprint.Fingerprint `json:"fingerprint,omitempty"`
	ExplicitVersions    []string                `json:"explicitVersions,omitempty"`
	InputVersion        int                     `json:"inputVersion"`
	DepotWitnesses      map[string]string       `json:"depotWitnesses,omitempty"`
	Check               string                  `json:"check"`
	RequestedComponents []string                `json:"requestedComponents"`
	Decision            string                  `json:"decision"`
	Symbols             []string                `json:"symbols,omitempty"`
	Scope               string                  `json:"scope"`
	Command             []string                `json:"command"`
	Files               []string                `json:"files"`
	Reason              string                  `json:"reason"`
	InputFiles          []string                `json:"inputFiles"`
	InputReason         string                  `json:"inputReason"`
	Inputs              InputDeclaration        `json:"inputs"`
	Witnesses           map[string]string       `json:"witnesses"`
	Environment         string                  `json:"environment"` // digest only; values can contain secrets.
}

type ComponentPlan struct {
	Component project.Component `json:"component"`
	Checks    []CheckSpec       `json:"checks"`
}

// Result records command outcome separately from input consistency.
// A passed command is not reusable evidence unless report inputs stayed consistent.
type Result struct {
	CheckSpec
	Status          string       `json:"status"`
	CheckedAt       time.Time    `json:"checkedAt"`
	RunID           string       `json:"runID"`
	RequestedAt     time.Time    `json:"requestedAt"`
	LookupSeconds   float64      `json:"lookupSeconds"`
	Reused          bool         `json:"reused"`
	ReuseReason     string       `json:"reuseReason"`
	ExitCode        *int         `json:"exitCode"`
	DurationSeconds float64      `json:"durationSeconds"`
	ObservedTests   *int         `json:"observedTests,omitempty"`
	TestTimings     []TestTiming `json:"testTimings,omitempty"`
	Stdout          string       `json:"stdout"`
	Stderr          string       `json:"stderr"`
	Diagnostic      string       `json:"diagnostic,omitempty"`
}

type ComponentResult struct {
	Component project.Component `json:"component"`
	Checks    []Result          `json:"checks"`
}

// InputDeclaration extends the owning Component inputs independently of
// affected-file selection. Components and Paths add explicit cross-Component inputs.
// Witnesses are caller-selected external/ignored receipt files, never their contents.
// DisableReuse permits real checks in environments without trustworthy receipts.
type InputDeclaration struct {
	Components   []string `json:"components,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	Witnesses    []string `json:"witnesses,omitempty"`
	DisableReuse bool     `json:"disableReuse,omitempty"`
}

// DisplayScope renders the decision for actions without an execution scope.
func (s CheckSpec) DisplayScope() string {
	if s.Scope != "" {
		return s.Scope
	}
	return s.Decision
}
