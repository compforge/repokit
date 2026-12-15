package validation

import (
	"context"
	"errors"
	"log/slog"

	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/validation/history"
)

type InputVerification = history.InputVerification

// +spec=Only an observed mismatch proves a change. Failed observations grant no reusable evidence.
// +link=repo://docs/validation.md
func verifyInputs(ctx context.Context, plan ValidationPlan, phase string) (InputVerification, error) {
	v := InputVerification{State: "unknown", Phase: phase}
	snap, err := analysis.CaptureSnapshot(ctx, analysis.InputRequest{Repository: plan.Checkout})
	switch {
	case err != nil:
		v.Reason = "snapshot_failed"
	case !snap.Complete:
		v.Reason = "snapshot_incomplete"
	case snap.Snapshot != plan.Snapshot:
		v.State, v.Reason = "changed", "snapshot_mismatch"
	default:
		var match bool
		match, err = validationWitnessesMatch(plan)
		switch {
		case err != nil:
			v.Reason = "witness_unreadable"
		case !match:
			v.State, v.Reason = "changed", "witness_mismatch"
		default:
			v.State = "consistent"
		}
	}
	if v.State == "unknown" {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			v.Reason = "deadline_exceeded"
		} else if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
			v.Reason = "canceled"
		}
	}
	if v.State != "consistent" {
		slog.WarnContext(ctx, "validation input verification unsuccessful", "phase", phase, "state", v.State, "reason", v.Reason, "checkout", plan.Checkout)
	}
	return v, err
}

func (r *ValidationReport) verify(ctx context.Context, plan ValidationPlan, phase string) error {
	v, err := verifyInputs(ctx, plan, phase)
	r.Verification = v
	r.InputsConsistent = v.State == "consistent" && phase == "inputs.after"
	if v.State != "consistent" {
		r.Passed = false
		message := "input verification unavailable: " + v.Reason
		if v.State == "changed" {
			message = "inputs changed during validation"
			if phase == "inputs.before" {
				message = "inputs changed after planning; no checks executed"
			}
		}
		if err != nil {
			message += ": " + err.Error()
		}
		r.Diagnostics = append(r.Diagnostics, message)
	}
	return err
}
