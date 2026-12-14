package validation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/compforge/repokit/toolkit/go/internal/makefile"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

func validationMakeContract(ctx context.Context, checkout, component string) (makefile.Contract, error) {
	directory := filepath.Join(checkout, component)
	real, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return makefile.Contract{}, err
	}
	if real != directory {
		return makefile.Contract{}, fmt.Errorf("Component %q crosses a symlink", component)
	}
	makePath := filepath.Join(directory, "Makefile")
	info, err := os.Lstat(makePath)
	if err == nil && !info.Mode().IsRegular() {
		return makefile.Contract{}, fmt.Errorf("Component %q Makefile must be a regular file", component)
	}
	text, err := os.ReadFile(makePath)
	if errors.Is(err, os.ErrNotExist) {
		return makefile.Contract{}, nil
	}
	if err != nil {
		return makefile.Contract{}, err
	}
	return makefile.Parse(ctx, text), nil
}

// Each selected Component/check is planned once; Makefile recipes own any further orchestration.
func appendValidationCheck(plan *ValidationPlan, component project.Binding, spec CheckSpec) {
	for i := range plan.Components {
		if plan.Components[i].Component.Root == component.Root {
			plan.Components[i].Checks = append(plan.Components[i].Checks, spec)
			return
		}
	}
	plan.Components = append(plan.Components, ComponentValidationPlan{Component: component, Checks: []CheckSpec{spec}})
}

type checkTarget struct {
	component     project.Binding
	contract      makefile.Contract
	check, target string
	nonLeaf       bool
}

// +spec=Only runnable local checks can request a comparison. A check with no Makefile entry has a final reason before any baseline lookup.
// +link=component://docs/validation.md
func discoverTargets(ctx context.Context, req ValidationRequest, layout project.Layout, checkout string, checks []string, files map[string][]string) ([]checkTarget, error) {
	// +spec=Leaf status comes from the complete layout, before selection by Component, file or impact.
	parents := make(map[string]bool)
	for _, c := range layout.Components {
		for dir := c.Root; dir != "."; {
			dir = path.Dir(dir)
			parents[dir] = true
		}
	}
	selected := map[string]bool{}
	for _, root := range req.Components {
		selected[root] = false
	}
	var targets []checkTarget
	for _, component := range layout.Components {
		if req.Components != nil {
			if _, ok := selected[component.Root]; !ok {
				continue
			}
			selected[component.Root] = true
		}
		if len(req.Files) > 0 && len(files[component.Root]) == 0 {
			continue
		}
		if parents[component.Root] {
			for _, check := range checks {
				targets = append(targets, checkTarget{component: component, check: check, nonLeaf: true})
			}
			continue
		}
		contract, err := validationMakeContract(ctx, checkout, component.Root)
		if err != nil {
			return nil, err
		}
		for _, check := range checks {
			targets = append(targets, checkTarget{component: component, contract: contract, check: check, target: validationTarget(contract, check)})
		}
	}
	for root, found := range selected {
		if !found {
			return nil, fmt.Errorf("unknown Component %q", root)
		}
	}
	return targets, nil
}

func (t checkTarget) missingReason() string {
	if t.nonLeaf {
		return "non-leaf Component"
	}
	if t.contract.Targets == nil {
		return "Component has no Makefile"
	}
	if t.check == "build" {
		return "Makefile has no build target"
	}
	return "Makefile does not declare a supported " + t.check + " target"
}
