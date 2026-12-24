// Package commit prepares explicit index content and confirms native Git commits.
package commit

import (
	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/git/candidate"
)

type Selection = candidate.Selection
type Intent = candidate.Intent
type Change = candidate.Change
type Options struct {
	Intent
	Message string
}
type Phase struct {
	Name            string  `json:"name"`
	DurationSeconds float64 `json:"durationSeconds"`
}
type Diagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type Report struct {
	Intent
	Checkout       string       `json:"checkout"`
	Action         string       `json:"action"`
	Changes        []Change     `json:"changes"`
	Empty          bool         `json:"empty"`
	Attempted      bool         `json:"attempted"`
	Commit         string       `json:"commit,omitempty"`
	ActualTree     string       `json:"actualTree,omitempty"`
	Parents        []string     `json:"parents"`
	Confirmed      bool         `json:"confirmed"`
	IndexInstalled bool         `json:"indexInstalled"`
	RecoveryPath   string       `json:"recoveryPath,omitempty"`
	Diagnostics    []Diagnostic `json:"diagnostics"`
	Phases         []Phase      `json:"phases"`
}

func failure(code, message string) error {
	return &errs.Error{Code: "git.commit_" + code, Message: message}
}
