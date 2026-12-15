package action

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// History owns storage and eligibility. Results are published by the caller
// after verifying that the observed inputs stayed stable.
type History interface {
	Lookup(context.Context, string, CheckSpec) (*Result, string)
	Started(context.Context, string, CheckSpec) string
}

// Execute uses the sealed fingerprint. A miss always runs the original selection.
// +spec=A hit preserves the original Run and its output. Only a real start creates a new Run.
// +link=repo://docs/validation.md
func Execute(ctx context.Context, in Input, history History) Result {
	spec := in.Spec
	var requested time.Time
	var lookupSeconds float64
	var reason string
	if history != nil {
		requested = time.Now().UTC()
		if spec.Fingerprint != "" {
			lookup := time.Now()
			var previous *Result
			previous, reason = history.Lookup(ctx, in.Component, spec)
			lookupSeconds = time.Since(lookup).Seconds()
			if previous != nil {
				result := *previous
				result.CheckSpec = spec
				result.Reused, result.ReuseReason = true, reason
				result.RequestedAt, result.LookupSeconds = requested, lookupSeconds
				slog.InfoContext(ctx, "validation check reused", "component", in.Component, "check", spec.Check, "run", result.RunID)
				return result
			}
		} else {
			reason = "action fingerprint unavailable"
			if spec.Check == "build" {
				reason = "build requires current artifact execution"
			}
		}
		slog.DebugContext(ctx, "validation check reuse missed", "checkout", in.Checkout, "component", in.Component, "check", spec.Check, "reason", reason)
		in.onStart = func() string { return history.Started(ctx, in.Component, spec) }
	}
	started := time.Now()
	result := Resolve(spec.Check).Run(ctx, in)
	result.CheckedAt, result.DurationSeconds = time.Now().UTC(), time.Since(started).Seconds()
	result.RequestedAt, result.LookupSeconds, result.ReuseReason = requested, lookupSeconds, reason
	return result
}

// +spec=A failed sibling does not cancel the queue. A canceled caller cannot start further processes.
// +link=repo://docs/validation.md
// Run schedules the selected actions in stable result order.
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
