//go:build darwin || linux

package validation_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	repokit "github.com/compforge/repokit/toolkit/go"
	"github.com/compforge/repokit/toolkit/go/internal/git"
)

// +case=All validation execution entrypoints wait for active reclamation, including requests without history. Planning remains available.
func TestExecutionWaitsForCheckoutReclamation(t *testing.T) {
	ctx := context.Background()
	root := validationRepo(t, "test format:\n\t@touch executed.out\n")
	unlock, err := git.LockDirectory(ctx, root, true)
	if err != nil || unlock == nil {
		t.Fatalf("exclusive checkout lease: %v", err)
	}
	defer unlock()
	req := repokit.ValidationRequest{Repository: root, Checks: []string{"test"}}
	plan, err := repokit.PlanValidation(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]func(context.Context) (repokit.ValidationReport, error){
		"validate": func(c context.Context) (repokit.ValidationReport, error) { return repokit.Validate(c, req) },
		"frozen":   func(c context.Context) (repokit.ValidationReport, error) { return repokit.ExecuteValidation(c, plan) },
		"format":   func(c context.Context) (repokit.ValidationReport, error) { return repokit.Format(c, req) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			wait, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			r, err := call(wait)
			if !errors.Is(err, context.DeadlineExceeded) || len(r.Phases) != 1 || r.Phases[0].Name != "checkout.acquire" || r.Phases[0].Interruption != "deadline_exceeded" {
				t.Fatal(r, err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, "executed.out")); !os.IsNotExist(err) {
		t.Fatal("Make executed during reclamation", err)
	}
}
