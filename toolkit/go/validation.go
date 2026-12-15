package repokit

import (
	"context"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/validation"
)

// ComponentChanges distinguishes direct owners, removed components and dependency-only observations.
type ComponentChanges = analysis.ComponentChanges

// ValidationPhase reports current-invocation wall time at a validation stage boundary.
type ValidationPhase = validation.Phase

// ValidationRequest selects Makefile checks and their Component/file scope.
type ValidationRequest = validation.ValidationRequest

// CheckSpec freezes one Component Action invocation, its scope and execution inputs.
type CheckSpec = validation.CheckSpec

// CheckInputDeclaration declares complete check inputs and dependency receipts.
type CheckInputDeclaration = validation.CheckInputDeclaration

// ComponentValidationPlan groups frozen checks by their execution Component.
type ComponentValidationPlan = validation.ComponentValidationPlan

// ValidationPlan is a live, content-bound plan; its JSON is not an executable artifact.
type ValidationPlan = validation.ValidationPlan

// CheckResult records command outcome independently of input verification.
type CheckResult = validation.CheckResult

// TestTiming is runner-reported package or test elapsed time; durations can overlap.
type TestTiming = validation.TestTiming

// ComponentValidationResult groups check outcomes by execution Component.
type ComponentValidationResult = validation.ComponentValidationResult

// InputVerification reports the observed state, comparison phase and failure reason.
type InputVerification = validation.InputVerification

// ValidationReport records execution and input consistency, not merge permission.
type ValidationReport = validation.ValidationReport

// PlanValidation reads the checkout and freezes Makefile checks without executing them.
func PlanValidation(ctx context.Context, req ValidationRequest) (ValidationPlan, error) {
	result, err := validation.PlanValidation(ctx, req)
	return result, errs.Wrap(err, "validation.plan_failed", "validation.plan", req.Repository)
}

// ExecuteValidation runs a live frozen plan and verifies its input consistency.
func ExecuteValidation(ctx context.Context, plan ValidationPlan) (ValidationReport, error) {
	result, err := validation.ExecuteValidation(ctx, plan)
	return result, errs.Wrap(err, "validation.execution_failed", "validation.execute", plan.Checkout)
}

// Validate completes optional formatting before planning and executing checks. By default it selects lint, test and build.
func Validate(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	result, err := validation.Validate(ctx, req)
	return result, errs.Wrap(err, "validation.failed", "validation", req.Repository)
}

// Format runs formatting without granting lint/test evidence.
func Format(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	result, err := validation.Format(ctx, req)
	return result, errs.Wrap(err, "validation.format_failed", "validation.format", req.Repository)
}

// Lint plans and executes only lint checks.
func Lint(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	result, err := validation.Lint(ctx, req)
	return result, errs.Wrap(err, "validation.lint_failed", "validation.lint", req.Repository)
}

// Test plans and executes only test checks.
func Test(ctx context.Context, req ValidationRequest) (ValidationReport, error) {
	result, err := validation.Test(ctx, req)
	return result, errs.Wrap(err, "validation.test_failed", "validation.test", req.Repository)
}

// ValidationHistory summarizes retained actual executions and reuse requests.
type ValidationHistory = validation.ValidationHistory
type HistoryCounts = validation.HistoryCounts

// ValidationHistories contains retained per-repository statistics and read diagnostics.
type ValidationHistories = validation.ValidationHistories

// ReadValidationHistories reads existing stores without requiring their checkouts.
// Missing directories are empty; unreadable stores are excluded with diagnostics.
func ReadValidationHistories(ctx context.Context, directory string) (ValidationHistories, error) {
	result, err := validation.ReadValidationHistories(ctx, directory)
	return result, errs.Wrap(err, "validation.history_failed", "validation.history", directory)
}

// ReadValidationHistory reads statistics without running checks.
func ReadValidationHistory(ctx context.Context, directory, checkout string) (ValidationHistory, error) {
	result, err := validation.ReadValidationHistory(ctx, directory, checkout)
	return result, errs.Wrap(err, "validation.history_failed", "validation.history", checkout)
}

// Retained-run queries expose validation-owned history without executing checks.
type ValidationRunQuery = validation.ValidationRunQuery
type ValidationRun = validation.ValidationRun
type ValidationRunList = validation.ValidationRunList
type ValidationRunInputSummary = validation.ValidationRunInputSummary
type ValidationRunDetail = validation.ValidationRunDetail
type ValidationRunInputs = validation.ValidationRunInputs
type ValidationInputFile = validation.ValidationInputFile
type ValidationEvidenceIssue = validation.ValidationEvidenceIssue

func ListValidationRuns(ctx context.Context, query ValidationRunQuery) (ValidationRunList, error) {
	result, err := validation.ListValidationRuns(ctx, query)
	return result, errs.Wrap(err, "validation.history_failed", "validation.history.list", query.Repository)
}

func ReadValidationRun(ctx context.Context, directory, checkout, runID string) (ValidationRunDetail, error) {
	result, err := validation.ReadValidationRun(ctx, directory, checkout, runID)
	return result, errs.Wrap(err, "validation.history_failed", "validation.history.show", runID)
}
