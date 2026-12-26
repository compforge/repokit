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

	"github.com/compforge/repokit/toolkit/go/internal/action"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	gitenv "github.com/compforge/repokit/toolkit/go/internal/git/env"
	"github.com/compforge/repokit/toolkit/go/internal/makefile"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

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
	if req.Base != "" && req.Impact != nil {
		return ValidationPlan{}, errors.New("base and impact are alternative selections")
	}
	if req.Base != "" && len(req.Files) > 0 {
		return ValidationPlan{}, errors.New("files and base are alternative selections")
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
	checks := req.Checks
	if checks == nil {
		checks = []string{"lint", "test", "build"}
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
		return ValidationPlan{}, errors.New("impact does not describe current checkout contents")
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
		case "_", "SHLVL", "PWD", "OLDPWD", "LINT_FILES", "TEST_FILES", "TEST_SYMBOLS", "FORMAT_FILES", "BUILD_FILES":
			continue
		}
		if makefile.IsControlVariable(key) || (req.Environment == nil && key == "CODEX_TOOL_CALL_ID") {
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
	filesByComponent := map[string][]string{}
	for _, name := range req.Files {
		if name == "" || filepath.IsAbs(name) || filepath.ToSlash(filepath.Clean(name)) != name || name == ".." || strings.HasPrefix(name, "../") {
			return ValidationPlan{}, fmt.Errorf("selected file %q must be normalized and repository-relative", name)
		}
		owner := layout.Repository.Owner(name)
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
	targets, err := discoverTargets(ctx, req, layout.Repository, plan.Checkout, checks, filesByComponent)
	if err != nil {
		return ValidationPlan{}, err
	}
	selection, err := selectChanges(ctx, req, targets, observed, auto, &phases)
	if err != nil {
		return ValidationPlan{}, err
	}
	plan.Impact, plan.Changes = selection.report, selection.changes
	plan.Mode = "full"
	if len(req.Files) > 0 {
		plan.Mode = "files"
	} else if auto || req.Base != "" || req.Impact != nil {
		plan.Mode = "changes"
	}
	phases.start("planning.checks")
	tags := req.Tags
	if tags == nil {
		tags = []string{"source", "test", "config", "manifest", "lockfile"}
	}
	planner := actionPlanner{
		checkout: plan.Checkout, layout: layout.Repository, selection: selection,
		mode: plan.Mode, explicitComponents: req.Components != nil, tags: tags, workers: budgets,
	}
	for _, entry := range targets {
		spec, err := planner.plan(ctx, entry, filesByComponent[entry.component.Root])
		if err != nil {
			return ValidationPlan{}, err
		}
		spec.Environment = hex.EncodeToString(digest[:])
		appendValidationCheck(&plan, entry.component, spec)
	}
	phases.start("planning.inputs")
	sort.Slice(plan.Components, func(i, j int) bool { return plan.Components[i].Component.Root < plan.Components[j].Component.Root })
	for i := range plan.Components {
		group := &plan.Components[i]
		for j := range group.Checks {
			spec := &group.Checks[j]
			if spec.Decision != "selected" {
				spec.InputFiles, spec.InputReason = []string{}, "no execution inputs"
				spec.Witnesses = map[string]string{}
				continue
			}
			declaration := req.Inputs[group.Component.Root][spec.Check]
			spec.Inputs = declaration
			spec.Witnesses, err = validateDeclaration(plan.Checkout, layout.Repository, group.Component.Root, declaration)
			if err != nil {
				return ValidationPlan{}, fmt.Errorf("%s %s inputs: %w", group.Component.Root, spec.Check, err)
			}
			spec.InputFiles, spec.InputReason = selectInputs(plan.manifest, layout.Repository, group.Component.Root, declaration)
			if err := attachDepotInputs(plan.Checkout, layout.Repository, group.Component.Root, spec, captured.Contents.Files); err != nil {
				return ValidationPlan{}, err
			}
			spec.ExplicitVersions = explicitVersions(plan.manifest, layout.Repository, *spec)
			fp, fpErr := action.Identify(action.Resolve(spec.Check), plan.actionInput(group.Component.Root, *spec))
			if fpErr != nil {
				slog.WarnContext(ctx, "Action fingerprint unavailable", "component", group.Component.Root, "action", spec.Check, "error", fpErr)
				spec.InputReason += "; fingerprint unavailable: " + fpErr.Error()
			}
			spec.Fingerprint = fp
		}
	}
	plan.seal = planSeal(plan)
	return plan, nil
}

func (plan *ValidationPlan) actionInput(root string, spec CheckSpec) action.Input {
	return action.Input{Checkout: plan.Checkout, Component: root, Spec: spec, Materials: plan.manifest.Files, Environment: plan.environment}
}

func validationFiles(root, component string, layout project.Repository, candidates []string) ([]string, string) {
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
