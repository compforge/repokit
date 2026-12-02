package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/compforge/repokit/toolkit/go/internal/git"
)

type BinCleanOptions struct {
	Home    string
	DryRun  bool
	Outputs []string
}

// CleanBins independently releases the selected checkout's owned dependency/ output
// directories. Shared physical paths are coalesced and paths outside the checkout are retained.
// +spec=Preparation and validation pin the checkout; release requires its exclusive use. Cleanup never follows a shared external directory or removes tracked files; interrupted release remains recoverable.
// +link=component://docs/depot.md
func CleanBins(ctx context.Context, repo string, options BinCleanOptions) (WorktreeCleanReport, error) {
	report := WorktreeCleanReport{Actions: []WorktreeAction{}, Errors: []string{}, DryRun: options.DryRun}
	info, err := Checkout(ctx, repo)
	if err != nil {
		return report, err
	}
	unlock, err := topologyLease(ctx, info.CommonDir, true)
	if err != nil {
		return report, err
	}
	defer unlock()
	policy, err := LoadWorktreePolicy(ctx, repo, options.Home)
	if err != nil {
		return report, err
	}
	if options.Outputs != nil {
		policy.Outputs = options.Outputs
	}
	if err := policy.Validate(); err != nil {
		return report, err
	}
	unpin, err := git.LockDirectory(ctx, info.Root, true)
	if err != nil {
		return report, err
	}
	if unpin == nil {
		report.Actions = append(report.Actions, WorktreeAction{Action: "release_environment", Path: info.Root, Status: "skipped", Reason: checkoutInUse})
		return report, nil
	}
	defer unpin()
	busy, err := writerInUse(ctx, info.Root)
	if err != nil {
		return report, err
	}
	if busy {
		report.Actions = append(report.Actions, WorktreeAction{Action: "release_environment", Path: info.Root, Status: "skipped", Reason: checkoutInUse})
		return report, nil
	}
	roots, release, err := lockDepotCheckouts(ctx, info.Root)
	if err != nil {
		return report, err
	}
	defer release()
	directories, err := checkoutEnvironments(ctx, roots, &policy, !options.DryRun)
	if err != nil {
		return report, err
	}
	var inspectionErr error
	for _, directory := range directories {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if directory.skipReason != "" {
			report.Actions = append(report.Actions, WorktreeAction{Action: "release_environment", Path: directory.path, Status: "skipped", Reason: directory.skipReason})
			continue
		}
		size, err := releaseBin(ctx, directory, options.DryRun)
		action := WorktreeAction{Action: "release_environment", Path: directory.path, Reason: "explicit", Status: "planned", EstimatedBytes: size}
		if err != nil {
			action.Status = "failed"
			action.Reason = err.Error()
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", directory.path, err))
			inspectionErr = errors.Join(inspectionErr, directory.err)
		} else if !options.DryRun {
			action.Status = "completed"
		}
		report.Actions = append(report.Actions, action)
	}
	return report, errors.Join(inspectionErr, ctx.Err())
}

// releaseBin runs under the caller's checkout lease after inspection.
func releaseBin(ctx context.Context, bin environmentDirectory, dryRun bool) (int64, error) {
	if bin.err != nil {
		return 0, bin.err
	}
	if bin.path == bin.owner || !withinDirectory(bin.owner, bin.path) {
		return 0, errors.New("invalid Bin deletion boundary")
	}
	size, err := directoryBytes(ctx, bin.path)
	if err == nil && !dryRun {
		err = releaseEnvironment(ctx, bin.owner, bin.path)
	}
	return size, err
}
