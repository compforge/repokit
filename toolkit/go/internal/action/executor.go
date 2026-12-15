package action

import (
	"context"
	"sync"
	"time"
)

// +spec=A failed sibling does not cancel the queue. A canceled caller cannot start further processes.
// +link=repo://docs/validation.md
// Run schedules the selected actions. The callback owns lookup and recording around Execute.
func Run(ctx context.Context, groups []ComponentPlan, limit int, run func(string, CheckSpec) Result) []ComponentResult {
	results := make([]ComponentResult, len(groups))
	var workers sync.WaitGroup
	slots := make(chan struct{}, limit)
	for i, group := range groups {
		checks := make([]Result, len(group.Checks))
		results[i] = ComponentResult{Component: group.Component, Checks: checks}
		for j, spec := range group.Checks {
			checks[j] = Result{CheckSpec: spec, Status: spec.Decision, CheckedAt: time.Now().UTC()}
			if spec.Decision != "selected" {
				continue
			}
			slots <- struct{}{}
			workers.Go(func() {
				defer func() { <-slots }()
				if err := ctx.Err(); err != nil {
					checks[j].Status = "cancelled"
					checks[j].Diagnostic = err.Error()
					return
				}
				checks[j] = run(group.Component.Root, spec)
			})
		}
	}
	workers.Wait()
	return results
}

// Outcome preserves a known failure separately from interrupted execution.
func Outcome(groups []ComponentResult) (complete, passed bool) {
	complete, passed = true, true
	for _, group := range groups {
		for _, result := range group.Checks {
			switch result.Status {
			case "passed", "skipped":
			case "failed", "unavailable":
				passed = false
			default:
				complete, passed = false, false
			}
		}
	}
	return complete, passed
}
