package validation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	gitenv "github.com/compforge/repokit/toolkit/go/internal/git/env"
	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	"github.com/compforge/repokit/toolkit/go/internal/project"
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
	Checks               []string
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

// CheckSpec freezes one Component/check invocation. Scope is full, focused,
// skipped or unavailable. The executor does not rediscover targets or select files.
type CheckSpec struct {
	InputVersion        int                   `json:"inputVersion"`
	DepotWitnesses      map[string]string     `json:"depotWitnesses,omitempty"`
	Check               string                `json:"check"`
	RequestedComponents []string              `json:"requestedComponents"`
	Scope               string                `json:"scope"`
	Command             []string              `json:"command"`
	Files               []string              `json:"files"`
	Reason              string                `json:"reason"`
	InputFiles          []string              `json:"inputFiles"`
	InputReason         string                `json:"inputReason"`
	Inputs              CheckInputDeclaration `json:"inputs"`
	Witnesses           map[string]string     `json:"witnesses"`
	Environment         string                `json:"environment"` // digest only; values can contain secrets.
}

type ComponentValidationPlan struct {
	Component project.Binding `json:"component"`
	Checks    []CheckSpec     `json:"checks"`
}

// ValidationPlan is a live, content-bound plan. JSON is an observation, not an
// executable artifact: runtime environment and the integrity seal are private.
type ValidationPlan struct {
	Phases        []Phase                   `json:"phases,omitempty"`
	Impact        *analysis.Report          `json:"impact,omitempty"`
	Checkout      string                    `json:"checkout"`
	Snapshot      string                    `json:"snapshot"`
	Components    []ComponentValidationPlan `json:"components"`
	Concurrency   int                       `json:"concurrency"`
	InputID       string                    `json:"inputID"`
	environment   []string
	historyDir    string
	retentionDays int
	force         bool
	manifest      inputManifest
	seal          string
}

// CheckResult records command outcome separately from round-level consistency.
// A passed command is not reusable evidence unless report inputs stayed consistent.
type CheckResult struct {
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
	TestTimings     []TestTiming `json:"testTimings,omitempty"`
	Stdout          string       `json:"stdout"`
	Stderr          string       `json:"stderr"`
	Diagnostic      string       `json:"diagnostic,omitempty"`
}

type ComponentValidationResult struct {
	Component project.Binding `json:"component"`
	Checks    []CheckResult   `json:"checks"`
}

// ValidationReport reports execution, not permission to commit or merge.
// Complete means every selected check reached a known terminal state.
// InputsConsistent independently guards evidence; unavailable is never Passed.
type ValidationReport struct {
	Phases           []Phase                     `json:"phases,omitempty"`
	InputID          string                      `json:"inputID"`
	History          *ValidationHistory          `json:"history,omitempty"`
	Impact           *analysis.Report            `json:"impact,omitempty"`
	Preparation      []ComponentValidationResult `json:"preparation,omitempty"`
	SchemaVersion    int                         `json:"schemaVersion"`
	InputsConsistent bool                        `json:"inputsConsistent"`
	Checkout         string                      `json:"checkout"`
	Snapshot         string                      `json:"snapshot"`
	Components       []ComponentValidationResult `json:"components"`
	Complete         bool                        `json:"complete"`
	Passed           bool                        `json:"passed"`
	Diagnostics      []string                    `json:"diagnostics"`
}

var checkOrder = []string{"format", "lint", "test", "build"}

var makeFilePath = regexp.MustCompile(`^[A-Za-z0-9_./@+][A-Za-z0-9_./@+:-]*$`)

// PlanValidation only reads the checkout. Preparation/formatting must precede it.
// +spec=Inherited tool call identity is removed from both execution and reuse inputs; explicit environments retain it
// +why=Per-invocation tracing metadata must not invalidate otherwise identical checks
// +spec=Makefile is the execution contract; absent targets never select language-specific commands
// +spec=Explicit files select their most specific Component owners; explicit Components constrain that selection before execution
// +spec=Checks select the first local Makefile target candidate; absent targets skip without root or language-tool fallback
// +spec=Recorded inputs bind execution evidence and never decide affected-file selection
// +spec=Worker overrides bind only the corresponding lint/test command and its reuse identity; omitted budgets preserve project defaults
// +link=component://docs/validation.md
func PlanValidation(ctx context.Context, req ValidationRequest) (result ValidationPlan, err error) {
	phases := phaseRecorder{ctx: ctx}
	defer func() {
		phases.finish()
		result.Phases = phases.phases
	}()
	budgets := map[string]int{"format": req.FormatWorkers, "lint": req.LintWorkers, "test": req.TestWorkers, "build": req.BuildWorkers}
	for _, workers := range budgets {
		if workers < 0 {
			return ValidationPlan{}, errors.New("validation worker budgets must be positive when supplied (zero uses project defaults)")
		}
	}
	auto := req.Automatic && req.Base == "" && req.Impact == nil && len(req.Files) == 0
	base := req.Base
	fallback := ""
	if auto {
		phases.start("planning.base")
		var err error
		base, err = automaticBase(ctx, req.Repository, req.Home)
		if err != nil {
			fallback = "automatic baseline unavailable: " + err.Error()
		}
	}
	if base != "" {
		if req.Impact != nil {
			return ValidationPlan{}, errors.New("base and impact are alternative selections")
		}
		phases.start("planning.impact")
		impact, err := analysis.Analyze(ctx, analysis.Request{Repository: req.Repository, Base: base, ChangedFiles: req.ChangedFiles})
		if err == nil {
			req.Impact = &impact
		} else if !auto || ctx.Err() != nil {
			return ValidationPlan{}, err
		} else {
			fallback = "automatic impact unavailable: " + err.Error()
		}
	}
	phases.start("planning.snapshot")
	captured, err := analysis.Capture(ctx, analysis.InputRequest{Repository: req.Repository})
	if err != nil {
		return ValidationPlan{}, err
	}
	observed := captured.Report
	if !observed.Complete {
		return ValidationPlan{}, errors.New("validation snapshot is incomplete")
	}
	phases.start("planning.layout")
	layout, err := analysis.Inspect(ctx, analysis.InputRequest{Repository: observed.Checkout})
	if err != nil {
		return ValidationPlan{}, err
	}
	if !layout.Complete {
		return ValidationPlan{}, errors.New("validation layout is incomplete")
	}
	phases.start("planning.checks")
	checks := req.Checks
	if checks == nil {
		checks = []string{"lint", "test"}
	}
	checks = slices.Clone(checks)
	sort.Slice(checks, func(i, j int) bool { return slices.Index(checkOrder, checks[i]) < slices.Index(checkOrder, checks[j]) })
	checks = slices.Compact(checks)
	for _, check := range checks {
		if !slices.Contains(checkOrder, check) {
			return ValidationPlan{}, fmt.Errorf("unsupported check %q", check)
		}
	}
	if len(req.Files) > 0 && req.Impact != nil {
		return ValidationPlan{}, errors.New("files and impact are alternative selections")
	}
	if req.Impact != nil && (req.Impact.Snapshot != observed.Snapshot || req.Impact.Input != "working_tree" || req.Impact.Checkout != observed.Checkout) {
		if !auto {
			return ValidationPlan{}, errors.New("impact does not describe current checkout contents")
		}
		req.Impact = nil
		fallback = "contents changed during automatic impact analysis"
	}
	env := req.Environment
	if env == nil {
		env = gitenv.ForCheckout(os.Environ())
	}
	// Make's inherited flags/overrides can turn a frozen full command into a dry-run,
	// another Makefile or a narrowed check. These control inputs belong to the plan.
	envMap := map[string]string{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsRune(entry, '\x00') {
			return ValidationPlan{}, errors.New("invalid execution environment")
		}
		switch key {
		case "_", "SHLVL", "PWD", "OLDPWD", "MAKEFILES", "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "GNUMAKEFLAGS", "MAKELEVEL", "LINT_FILES", "TEST_FILES", "FORMAT_FILES", "BUILD_FILES":
			continue
		}
		if req.Environment == nil && key == "CODEX_TOOL_CALL_ID" {
			continue
		}
		envMap[key] = value
	}
	env = make([]string, 0, len(envMap))
	for k, v := range envMap {
		env = append(env, k+"="+v)
	}
	sort.Strings(env)
	encoded, _ := json.Marshal(env)
	digest := sha256.Sum256(encoded)
	plan := ValidationPlan{Checkout: observed.Checkout, Snapshot: observed.Snapshot, Components: []ComponentValidationPlan{}, environment: env}
	plan.Impact = req.Impact
	plan.Concurrency = req.Concurrency
	if plan.Concurrency == 0 {
		plan.Concurrency = 3
	}
	if plan.Concurrency < 1 || plan.Concurrency > 64 {
		return ValidationPlan{}, errors.New("validation concurrency must be between 1 and 64")
	}
	if req.HistoryRetentionDays < 0 {
		return ValidationPlan{}, errors.New("history retention days must be non-negative")
	}
	plan.historyDir, plan.force = req.HistoryDir, req.Force
	plan.retentionDays = req.HistoryRetentionDays
	if plan.retentionDays == 0 {
		plan.retentionDays = 30
	}
	plan.InputID = rand.Text()
	plan.manifest = captureInputs(captured)
	selected := map[string]bool{}
	for _, root := range req.Components {
		selected[root] = false
	}
	filesByComponent := map[string][]string{}
	for _, name := range req.Files {
		if name == "" || filepath.IsAbs(name) || filepath.ToSlash(filepath.Clean(name)) != name || name == ".." || strings.HasPrefix(name, "../") {
			return ValidationPlan{}, fmt.Errorf("selected file %q must be normalized and repository-relative", name)
		}
		owner := layout.Layout.Owner(name)
		if owner == nil {
			return ValidationPlan{}, fmt.Errorf("selected file %q has no Component owner", name)
		}
		if req.Components != nil && !slices.Contains(req.Components, owner.Root) {
			return ValidationPlan{}, fmt.Errorf("selected file %q belongs to Component %q outside selected Components", name, owner.Root)
		}
		filesByComponent[owner.Root] = append(filesByComponent[owner.Root], name)
	}
	if len(req.Files) > 0 {
		slog.DebugContext(ctx, "validation file owners selected", "files", len(req.Files), "components", len(filesByComponent))
	}
	tags := req.Tags
	if tags == nil {
		tags = []string{"source", "test", "config", "manifest", "lockfile"}
	}
	var documentation map[string]bool
	if auto && req.Impact != nil && !req.Impact.Complete {
		documentation = documentationGaps(req.Impact)
	}
	for _, component := range layout.Components {
		if req.Components != nil {
			if _, ok := selected[component.Root]; !ok {
				continue
			}
			selected[component.Root] = true
		}
		if len(req.Files) > 0 && len(filesByComponent[component.Root]) == 0 {
			continue
		}
		contract, err := validationMakeContract(ctx, plan.Checkout, component.Root)
		if err != nil {
			return ValidationPlan{}, err
		}
		for _, check := range checks {
			spec := CheckSpec{InputVersion: 3, Check: check, RequestedComponents: []string{component.Root}, Scope: "full", Command: []string{}, Files: []string{}, Reason: "full Component check", Environment: hex.EncodeToString(digest[:])}
			candidates := slices.Clone(filesByComponent[component.Root])
			incrementalTest := false
			if req.Impact != nil {
				var impact *project.ComponentImpact
				for i := range req.Impact.Components {
					item := &req.Impact.Components[i]
					if item.Root == component.Root && item.Snapshot == "after" {
						impact = item
						break
					}
				}
				if impact == nil {
					return ValidationPlan{}, fmt.Errorf("impact missing current Component %q", component.Root)
				}
				if impact.AffectedFileCounts == nil {
					return ValidationPlan{}, fmt.Errorf("Component %q impact is missing affectedFileCounts", component.Root)
				}
				for _, count := range impact.AffectedFileCounts {
					if count < 0 {
						return ValidationPlan{}, errors.New("impact counts must be non-negative")
					}
				}
				relevant := false
				for _, tag := range tags {
					if impact.AffectedFileCounts[cg.Tag(tag)] > 0 {
						relevant = true
					}
				}
				if check == "build" {
					relevant = req.Components != nil || impact.Affected
				}
				incrementalTest = check == "test" && impact.RecommendedTests != nil
				incrementalLint := check == "lint" && impact.ChangedSourceFiles != nil
				if incrementalLint || incrementalTest {
					candidates = impact.ChangedSourceFiles
					spec.Reason = "no changed source or test files"
					if incrementalTest {
						candidates = impact.RecommendedTests
						relevant = relevant || slices.Contains(tags, "test")
						spec.Reason = "no directly matched test files"
					}
					if !relevant || len(candidates) == 0 {
						spec.Scope = "skipped"
						if !relevant && len(candidates) > 0 {
							spec.Reason = "no selected validation tags"
						}
						appendValidationCheck(&plan, component, spec)
						continue
					}
				} else if gap := firstValidationGap(documentation, impact.FallbackReasons, req.Impact.Unowned.FallbackReasons); auto && gap != "" {
					spec.Reason = "incomplete impact; full Component check: " + gap
				} else if !relevant {
					spec.Scope = "skipped"
					spec.Reason = "no selected validation tags"
					if check == "build" {
						spec.Reason = "Component unaffected by selected changes"
					}
					appendValidationCheck(&plan, component, spec)
					continue
				} else {
					candidates = impact.AffectedFiles
					if check == "test" {
						candidates = impact.TestFiles
					}
					spec.Reason = "affected Component; canonical full check"
				}
			} else if fallback != "" {
				if check == "lint" || check == "test" {
					spec.Scope, spec.Reason = "unavailable", fallback
					appendValidationCheck(&plan, component, spec)
					continue
				}
				spec.Reason = fallback + "; full Component check"
			}
			target := validationTarget(contract, check)
			if target == "" {
				spec.Scope = "skipped"
				spec.Reason = "Makefile does not declare a supported " + check + " target"
				if contract.Problem != "" {
					spec.Scope, spec.Reason = "unavailable", contract.Problem
				}
				slog.DebugContext(ctx, "validation target not selected", "component", component.Root, "check", check, "scope", spec.Scope, "reason", spec.Reason)
				appendValidationCheck(&plan, component, spec)
				continue
			}
			// Impact selects which artifacts to verify. Only an explicit file request may
			// narrow a build, and only if the project consumes BUILD_FILES.
			if check == "build" && req.Impact != nil {
				candidates = nil
			}
			variable := strings.ToUpper(check) + "_FILES"
			if check == "format" && !contract.Variables[variable] {
				variable = "LINT_FILES"
			}
			files, reason := validationFiles(plan.Checkout, component.Root, layout.Layout, candidates)
			if incrementalTest && (reason != "" || !contract.Variables[variable]) {
				spec.Scope, spec.Reason = "skipped", reason
				if reason == "" {
					spec.Reason = "Makefile does not support focused tests (TEST_FILES); use --full to run the suite"
				}
				appendValidationCheck(&plan, component, spec)
				continue
			}
			if len(candidates) > 0 {
				if reason != "" {
					spec.Reason = reason + "; canonical full check"
				} else if !contract.Variables[variable] {
					spec.Reason = variable + " contract missing; canonical full check"
				} else {
					spec.Scope = "focused"
					spec.Files = files
					spec.Reason = "selected files under Makefile " + variable + " contract"
				}
			}
			spec.Command = []string{"make", "-f", "Makefile", target}
			fileVariables := []string{"LINT_FILES", "TEST_FILES"}
			if !slices.Contains(fileVariables, variable) && contract.Variables[variable] {
				fileVariables = append(fileVariables, variable)
			}
			for _, name := range fileVariables {
				value := ""
				if name == variable {
					value = strings.Join(spec.Files, " ")
				}
				spec.Command = append(spec.Command, name+"="+value)
			}
			if workers := budgets[check]; workers > 0 {
				spec.Command = append(spec.Command, fmt.Sprintf("%s_WORKERS=%d", strings.ToUpper(check), workers))
				slog.DebugContext(ctx, "validation worker budget selected", "component", component.Root, "check", check, "workers", workers)
			}
			appendValidationCheck(&plan, component, spec)
		}
	}
	for root, found := range selected {
		if !found {
			return ValidationPlan{}, fmt.Errorf("unknown Component %q", root)
		}
	}
	phases.start("planning.inputs")
	sort.Slice(plan.Components, func(i, j int) bool { return plan.Components[i].Component.Root < plan.Components[j].Component.Root })
	for i := range plan.Components {
		group := &plan.Components[i]
		for j := range group.Checks {
			spec := &group.Checks[j]
			if spec.Scope == "skipped" || spec.Scope == "unavailable" {
				spec.InputFiles, spec.InputReason = []string{}, "no execution inputs"
				spec.Witnesses = map[string]string{}
				continue
			}
			declaration := req.Inputs[group.Component.Root][spec.Check]
			spec.Inputs = declaration
			spec.Witnesses, err = validateDeclaration(plan.Checkout, layout.Layout, group.Component.Root, declaration)
			spec.InputFiles, spec.InputReason = selectInputs(plan.manifest, layout.Layout, group.Component.Root, declaration)
			if err != nil {
				return ValidationPlan{}, fmt.Errorf("%s %s inputs: %w", group.Component.Root, spec.Check, err)
			}
			if err := attachDepotInputs(plan.Checkout, layout.Layout, group.Component.Root, spec, captured.Contents.Files); err != nil {
				return ValidationPlan{}, err
			}
		}
	}
	plan.seal = planSeal(plan)
	return plan, nil
}

func validationFiles(root, component string, layout project.Layout, candidates []string) ([]string, string) {
	files := []string{}
	for _, path := range candidates {
		if filepath.IsAbs(path) || filepath.ToSlash(filepath.Clean(path)) != path || path == ".." || strings.HasPrefix(path, "../") {
			return nil, "selected path is not normalized and repository-relative"
		}
		owner := layout.Owner(path)
		if owner == nil || owner.Root != component {
			return nil, "selected path no longer belongs to Component"
		}
		absolute := filepath.Join(root, filepath.FromSlash(path))
		info, err := os.Lstat(absolute)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "selected path is missing or not a regular file"
		}
		real, err := filepath.EvalSymlinks(absolute)
		if err != nil || real != absolute {
			return nil, "selected path crosses a symlink"
		}
		relative, err := filepath.Rel(filepath.Join(root, component), absolute)
		if err != nil || !makeFilePath.MatchString(relative) {
			return nil, "selected path cannot be represented by Make file-list contract"
		}
		files = append(files, filepath.ToSlash(relative))
	}
	sort.Strings(files)
	return slices.Compact(files), ""
}

func planSeal(plan ValidationPlan) string {
	plan.Phases = nil // Timing is an observation, not an executable input.
	encoded, _ := json.Marshal(plan)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// ExecuteValidation consumes only the frozen plan. Round-level captures guard evidence across concurrent checks.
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

// +spec=Concurrent history-backed validations of one checkout publish their round before the next caller reads history. Each worktree has its own lease.
func withValidationLease(ctx context.Context, repository, historyDir string, run func() (ValidationReport, error)) (ValidationReport, error) {
	started := time.Now()
	release, err := state.AcquireCheckoutUse(ctx, repository)
	if err != nil {
		return ValidationReport{Phases: []Phase{{Name: "checkout.wait", DurationSeconds: time.Since(started).Seconds()}}}, err
	}
	defer release()
	if historyDir != "" {
		var dir string
		dir, err = process.CheckoutPath(ctx, repository, "--git-dir")
		if err == nil {
			var unlock func()
			unlock, err = git.AcquireLease(ctx, filepath.Join(dir, "repokit-validation.lock"))
			if err == nil {
				defer unlock()
			}
		}
	}
	phase := Phase{Name: "checkout.wait", DurationSeconds: time.Since(started).Seconds()}
	if ctx.Err() != nil {
		return ValidationReport{Phases: []Phase{phase}}, ctx.Err()
	}
	// A read-only checkout can still execute checks and use completed history.
	if err != nil {
		slog.WarnContext(ctx, "validation checkout lease unavailable", "checkout", repository, "error", err)
	}
	report, runErr := run()
	report.Phases = append([]Phase{phase}, report.Phases...)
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
	report = ValidationReport{Impact: plan.Impact, SchemaVersion: 2, InputID: plan.InputID, Checkout: plan.Checkout, Snapshot: plan.Snapshot, Components: []ComponentValidationResult{}, Diagnostics: []string{}}
	for _, group := range plan.Components {
		for _, spec := range group.Checks {
			if spec.Check == "format" {
				return report, errors.New("format plans must run through Format or Validate before validation planning")
			}
		}
	}
	before, err := analysis.CaptureSnapshot(ctx, analysis.InputRequest{Repository: plan.Checkout})
	if err != nil {
		return report, err
	}
	if !before.Complete || before.Snapshot != plan.Snapshot || !validationWitnessesMatch(plan) {
		report.Diagnostics = append(report.Diagnostics, "inputs changed after planning; no checks executed")
		return report, nil
	}
	phases.start("history.open")
	history := beginHistory(ctx, plan)
	phases.start("checks")
	var workers sync.WaitGroup
	slots := make(chan struct{}, plan.Concurrency)
	for _, component := range plan.Components {
		results := make([]CheckResult, len(component.Checks))
		report.Components = append(report.Components, ComponentValidationResult{Component: component.Component, Checks: results})
		for i, spec := range component.Checks {
			results[i] = CheckResult{CheckSpec: spec, Status: spec.Scope, CheckedAt: time.Now().UTC()}
			if spec.Scope == "skipped" || spec.Scope == "unavailable" {
				continue
			}
			slots <- struct{}{}
			workers.Go(func() {
				defer func() { <-slots }()
				results[i] = runValidationCheck(ctx, plan, history, component.Component.Root, spec)
			})
		}
	}
	workers.Wait()
	report.Complete, report.Passed = true, true
	for _, group := range report.Components {
		for _, result := range group.Checks {
			if result.Status != "passed" && result.Status != "skipped" {
				report.Passed = false
			}
			if result.Status != "passed" && result.Status != "failed" && result.Status != "skipped" && result.Status != "unavailable" {
				report.Complete = false
			}
		}
	}
	phases.start("inputs.after")
	after, err := analysis.CaptureSnapshot(ctx, analysis.InputRequest{Repository: plan.Checkout})
	report.InputsConsistent = err == nil && after.Complete && after.Snapshot == plan.Snapshot && validationWitnessesMatch(plan)
	if !report.InputsConsistent {
		report.Passed = false
		message := "inputs changed during validation"
		if err != nil {
			message = "final content capture failed: " + err.Error()
		}
		report.Diagnostics = append(report.Diagnostics, message)
	}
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
		result = executeMakeStarted(ctx, filepath.Join(plan.Checkout, root), spec, plan.environment, func() string { return history.started(ctx, root, spec) })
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
