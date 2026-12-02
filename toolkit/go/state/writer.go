package state

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
)

const writerFile = "repokit-writer.json"

// CheckoutWriter identifies a cooperating writer across command invocations.
// Owner is an opaque caller identity. PID and expiration cover process and session lifetimes.
type CheckoutWriter struct {
	Owner     string    `json:"owner"`
	PID       int       `json:"pid"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type WriterResult struct {
	Checkout string          `json:"checkout"`
	Action   string          `json:"action"`
	Writer   *CheckoutWriter `json:"writer,omitempty"`
}

func activeWriter(admin string) (*CheckoutWriter, error) {
	var writer CheckoutWriter
	found, err := Read(filepath.Join(admin, writerFile), &writer)
	if err != nil || !found {
		return nil, err
	}
	if writer.Owner == "" || writer.PID < 0 || writer.ExpiresAt.IsZero() {
		return nil, errors.New("invalid checkout writer record")
	}
	if writer.ExpiresAt.After(time.Now()) || writerProcessAlive(writer.PID) {
		return &writer, nil
	}
	return nil, nil
}

// CheckoutWriterState queries, claims or releases a single checkout's writer.
// +spec=The winning claim survives CLI exit. Foreign claims and releases leave the winner intact.
// +link=component://docs/worktrees.md
func CheckoutWriterState(ctx context.Context, repo, action, owner string, pid int, ttl time.Duration) (WriterResult, error) {
	var result WriterResult
	info, err := worktree.Local(ctx, repo)
	if err != nil {
		return result, err
	}
	result.Checkout = info.Root
	if action != "status" {
		if owner == "" || (action != "claim" && action != "release") || (action == "claim" && (pid < 0 || ttl <= 0)) {
			return result, errors.New("invalid checkout writer operation or identity")
		}
		unlock, err := topologyLease(ctx, info.CommonDir, true)
		if err != nil {
			return result, err
		}
		defer unlock()
		// A cleanup that won the lease may have removed the target in the meantime.
		current, err := worktree.Local(ctx, repo)
		if err != nil {
			return result, err
		}
		if current != info {
			return result, errors.New("checkout changed before writer operation")
		}
	}
	return writerOperation(ctx, info, action, owner, pid, ttl)
}

func writerOperation(ctx context.Context, info CheckoutInfo, action, owner string, pid int, ttl time.Duration) (WriterResult, error) {
	result := WriterResult{Checkout: info.Root}
	writer, err := activeWriter(info.GitDir)
	if err != nil {
		return result, err
	}
	result.Writer = writer
	if writer == nil {
		result.Action = "free"
	} else {
		result.Action = "held"
	}
	if action == "status" {
		return result, nil
	}
	if writer != nil && writer.Owner != owner {
		result.Action = "busy"
		return result, nil
	}
	path := filepath.Join(info.GitDir, writerFile)
	if action == "release" {
		if writer != nil {
			if err := os.Remove(path); err != nil {
				return result, err
			}
			result.Action, result.Writer = "released", nil
		}
		return result, nil
	}
	writer = &CheckoutWriter{Owner: owner, PID: pid, ExpiresAt: time.Now().UTC().Add(ttl)}
	if err := Write(path, writer, ctx.Err); err != nil {
		return result, err
	}
	result.Action, result.Writer = "claimed", writer
	return result, nil
}

// Call under the topology lease, before mutating the selected checkout.
func writerInUse(ctx context.Context, root string) (bool, error) {
	admin, err := process.CheckoutPath(ctx, root, "--git-dir")
	if err != nil {
		return false, err
	}
	writer, err := activeWriter(admin)
	return writer != nil, err
}
