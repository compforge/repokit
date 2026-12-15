package validation

import (
	"context"
	"log/slog"
	"time"
)

// Phase is wall time spent in one sequential validation stage of this invocation.
// It is not a sum of concurrent checks or historical runner durations.
type Phase struct {
	Interruption    string  `json:"interruption,omitempty"`
	Name            string  `json:"name"`
	DurationSeconds float64 `json:"durationSeconds"`
}

// +spec=Phase observations measure actual sequential boundaries, including early returns; they never contribute to validation identity or reuse.
// +link=component://docs/validation.md
type phaseRecorder struct {
	ctx     context.Context
	phases  []Phase
	name    string
	started time.Time
}

func (r *phaseRecorder) start(name string) {
	r.finish()
	r.name, r.started = name, time.Now()
}

func (r *phaseRecorder) finish() {
	if r.name == "" {
		return
	}
	seconds := time.Since(r.started).Seconds()
	p := Phase{Name: r.name, DurationSeconds: seconds}
	if r.ctx.Err() != nil && r.name != "history.finish" {
		first := true
		for _, previous := range r.phases {
			if previous.Interruption != "" {
				first = false
				break
			}
		}
		if first {
			p.Interruption = "canceled"
			if r.ctx.Err() == context.DeadlineExceeded {
				p.Interruption = "deadline_exceeded"
			}
		}
	}
	r.phases = append(r.phases, p)
	slog.DebugContext(r.ctx, "validation phase finished", "phase", r.name, "duration_seconds", seconds)
	r.name = ""
}
