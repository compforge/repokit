package validation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/compforge/repokit/toolkit/go/internal/action"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	"github.com/compforge/repokit/toolkit/go/state"
)

// ValidationRequest selects Makefile-defined checks. Repository-relative Files select
// their most specific Component owners. Nil Components imposes no boundary; an empty
// slice selects none. Files and impact are alternative selections.
// Tags selects affected file roles for automatic checks.
type ValidationRequest struct {
	Automatic            bool   // Derive impact from the current branch when no explicit scope is supplied.
	Home                 string // RepoKit Home for managed branch provenance in automatic mode.
	Base                 string
	ChangedFiles         []string
	Repository           string
	Components           []string
	Checks               []string // nil selects lint, test and build. An explicit list replaces the defaults.
	Files                []string
	Impact               *analysis.Report
	Tags                 []string
	Concurrency          int // zero defaults to three concurrent checks.
	FormatWorkers        int // optional FORMAT_WORKERS override.
	BuildWorkers         int // optional BUILD_WORKERS override.
	LintWorkers          int // zero preserves the project default; positive overrides LINT_WORKERS for lint only.
	TestWorkers          int // zero preserves the project default; positive overrides TEST_WORKERS for test only.
	Inputs               map[string]map[string]CheckInputDeclaration
	HistoryDir           string   // empty disables persistent history; CLI supplies its default.
	Force                bool     // execute even when reusable history exists.
	HistoryRetentionDays int      // zero defaults to 30; expired event prefixes are truncated regardless of references.
	Environment          []string // nil inherits the caller environment without Git checkout overrides or tool call identity; never serialized.
}

type CheckSpec = action.CheckSpec
type CheckResult = action.Result
type CheckInputDeclaration = action.InputDeclaration
type ComponentValidationPlan = action.ComponentPlan
type ComponentValidationResult = action.ComponentResult
type TestTiming = action.TestTiming

// ValidationPlan is a live, content-bound plan. JSON is an observation, not an
// executable artifact: runtime environment and the integrity seal are private.
type ValidationPlan struct {
	Phases        []Phase                    `json:"phases,omitempty"`
	Mode          string                     `json:"mode"`
	Changes       *analysis.ComponentChanges `json:"componentChanges,omitempty"`
	Impact        *analysis.Report           `json:"impact,omitempty"`
	Checkout      string                     `json:"checkout"`
	Snapshot      string                     `json:"snapshot"`
	Components    []ComponentValidationPlan  `json:"components"`
	Concurrency   int                        `json:"concurrency"`
	InputID       string                     `json:"inputID"`
	environment   []string
	historyDir    string
	retentionDays int
	force         bool
	manifest      inputManifest
	seal          string
}

// ValidationReport reports execution, not permission to commit or merge.
// Complete means every selected check reached a known terminal state.
// InputsConsistent independently guards evidence; unavailable is never Passed.
type ValidationReport struct {
	Phases           []Phase                     `json:"phases,omitempty"`
	InputID          string                      `json:"inputID"`
	History          *ValidationHistory          `json:"history,omitempty"`
	Mode             string                      `json:"mode"`
	Changes          *analysis.ComponentChanges  `json:"componentChanges,omitempty"`
	Impact           *analysis.Report            `json:"impact,omitempty"`
	Preparation      []ComponentValidationResult `json:"preparation,omitempty"`
	SchemaVersion    int                         `json:"schemaVersion"`
	Verification     InputVerification           `json:"inputVerification"`
	InputsConsistent bool                        `json:"inputsConsistent"`
	Checkout         string                      `json:"checkout"`
	Snapshot         string                      `json:"snapshot"`
	Components       []ComponentValidationResult `json:"components"`
	Complete         bool                        `json:"complete"`
	Passed           bool                        `json:"passed"`
	Diagnostics      []string                    `json:"diagnostics"`
}

// ExecuteValidation consumes only the frozen plan. Before and after captures guard evidence across concurrent checks.
// +spec=Planning mismatch prevents execution; final input changes invalidate passing evidence without erasing terminal results
// +spec=The executor never recalculates the scope of a frozen command
// +link=component://docs/validation.md
func ExecuteValidation(ctx context.Context, plan ValidationPlan) (report ValidationReport, err error) {
	if plan.seal == "" || plan.seal != planSeal(plan) {
		return ValidationReport{}, errors.New("validation plan was modified or deserialized; plan again")
	}
	return withValidationLease(ctx, plan.Checkout, plan.historyDir, func() (ValidationReport, error) {
		return executeValidation(ctx, plan)
	})
}

// +spec=Concurrent history-backed validations of one checkout publish results before the next caller reads history. Each worktree has its own lease.
func withValidationLease(ctx context.Context, repository, historyDir string, run func() (ValidationReport, error)) (ValidationReport, error) {
	phases := phaseRecorder{ctx: ctx}
	phases.start("checkout.acquire")
	release, err := state.AcquireCheckoutUse(ctx, repository)
	if err != nil {
		phases.finish()
		return ValidationReport{Phases: phases.phases}, err
	}
	defer release()
	if historyDir != "" {
		dir, e := process.CheckoutPath(ctx, repository, "--git-dir")
		err = e
		if err == nil {
			phases.start("validation.wait")
			var unlock func()
			unlock, err = git.AcquireLease(ctx, filepath.Join(dir, "repokit-validation.lock"))
			if err == nil {
				defer unlock()
			}
		}
	}
	phases.finish()
	if ctx.Err() != nil {
		return ValidationReport{Phases: phases.phases}, ctx.Err()
	}
	// A read-only checkout can still execute checks and use completed history.
	if err != nil {
		slog.WarnContext(ctx, "validation checkout lease unavailable", "checkout", repository, "error", err)
	}
	report, runErr := run()
	report.Phases = append(phases.phases, report.Phases...)
	if err != nil {
		report.Diagnostics = append(report.Diagnostics, "validation checkout lease unavailable: "+err.Error())
	}
	return report, runErr
}

func executeValidation(ctx context.Context, plan ValidationPlan) (report ValidationReport, err error) {
	phases := phaseRecorder{ctx: ctx}
	phases.start("inputs.before")
	defer func() {
		phases.finish()
		report.Phases = phases.phases
	}()
	report = ValidationReport{Mode: plan.Mode, Changes: plan.Changes, Impact: plan.Impact, SchemaVersion: 2, InputID: plan.InputID, Checkout: plan.Checkout, Snapshot: plan.Snapshot, Components: []ComponentValidationResult{}, Diagnostics: []string{}}
	for _, group := range plan.Components {
		for _, spec := range group.Checks {
			if spec.Check == "format" {
				return report, errors.New("format plans must run through Format or Validate before validation planning")
			}
		}
	}
	if err := report.verify(ctx, plan, "inputs.before"); report.Verification.State != "consistent" {
		return report, err
	}
	phases.start("history.open")
	history := beginHistory(ctx, plan)
	phases.start("checks")
	report.Components = action.Run(ctx, plan.Components, plan.Concurrency, func(root string, spec CheckSpec) CheckResult {
		return runValidationCheck(ctx, plan, history, root, spec)
	})
	report.Complete, report.Passed = action.Outcome(report.Components)
	phases.start("inputs.after")
	// Preserve completed checks if the final comparison is unavailable.
	_ = report.verify(ctx, plan, "inputs.after")
	phases.start("history.finish")
	// Preserve terminal records even when execution exhausted its deadline.
	historyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	history.finish(historyCtx, &report)
	return report, nil
}

func runValidationCheck(ctx context.Context, plan ValidationPlan, history *historySession, root string, spec CheckSpec) CheckResult {
	var result CheckResult
	requested := time.Now().UTC()
	lookup := time.Now()
	previous, reason := history.reuse(ctx, root, spec)
	lookupSeconds := time.Since(lookup).Seconds()
	if previous != nil {
		result = *previous
		result.CheckSpec = spec
		result.Reused = true
		result.ReuseReason = reason
		slog.InfoContext(ctx, "validation check reused", "component", root, "check", spec.Check, "run", result.RunID)
	} else {
		slog.DebugContext(ctx, "validation check reuse missed", "checkout", plan.Checkout, "component", root, "check", spec.Check, "reason", reason)
		started := time.Now()
		result = action.Execute(ctx, filepath.Join(plan.Checkout, root), spec, plan.environment, func() string { return history.started(ctx, root, spec) })
		result.DurationSeconds = time.Since(started).Seconds()
		result.CheckedAt = time.Now().UTC()
		result.ReuseReason = reason
	}
	result.RequestedAt, result.LookupSeconds = requested, lookupSeconds
	return result
}

// Validate plans and executes the requested Component checks. Lint and Test use the same planner and executor.
func Validate(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	return withValidationLease(ctx, req.Repository, req.HistoryDir, func() (ValidationReport, error) {
		return validate(ctx, req)
	})
}

func validate(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	for _, check := range req.Checks {
		if !slices.Contains(checkOrder, check) {
			return ValidationReport{}, fmt.Errorf("unsupported check %q", check)
		}
	}
	var preparation []ComponentValidationResult
	var phases []Phase
	if req.Impact != nil && slices.Contains(req.Checks, "format") {
		return ValidationReport{}, errors.New("combined format requires Base or full selection; supplied impact cannot be refreshed after edits")
	}
	if slices.Contains(req.Checks, "format") {
		formatted, changed, err := formatValidation(ctx, req)
		if err != nil {
			return formatted, err
		}
		preparation = formatted.Preparation
		phases = formatted.Phases
		if len(req.ChangedFiles) > 0 {
			req.ChangedFiles = append(slices.Clone(req.ChangedFiles), changed...)
		}
		if !formatted.Passed || !formatted.Complete {
			return formatted, nil
		}
		req.Checks = slices.DeleteFunc(slices.Clone(req.Checks), func(check string) bool { return check == "format" })
		if len(req.Checks) == 0 {
			return formatted, nil
		}
	}
	plan, err := PlanValidation(ctx, req)
	phases = append(phases, plan.Phases...)
	if err != nil {
		return ValidationReport{Preparation: preparation, Phases: phases}, err
	}
	report, err := executeValidation(ctx, plan)
	report.Phases = append(phases, report.Phases...)
	report.Preparation = preparation
	return report, err
}
func Lint(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	req.Checks = []string{"lint"}
	return Validate(ctx, req)
}
func Test(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	req.Checks = []string{"test"}
	return Validate(ctx, req)
}
