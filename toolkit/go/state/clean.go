package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	repogit "github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/compforge/repokit/toolkit/go/errs"
)

// WorktreePolicy retains the newest linked checkouts and prepared environments.
type WorktreePolicy struct {
	MaxCount    int      `json:"max_count"`
	MaxPrepared int      `json:"max_prepared"`
	Outputs     []string `json:"outputs,omitempty"`
}

// DefaultWorktreePolicy returns the per-clone limits before configuration overrides.
func DefaultWorktreePolicy() WorktreePolicy {
	return WorktreePolicy{MaxCount: 5, MaxPrepared: 3}
}

// WorktreeLimits overrides individual repository settings for a single cleanup.
type WorktreeLimits struct {
	MaxCount    *int
	MaxPrepared *int
}

const invalidWorktreeLimits = "worktree limits require 0 <= max_prepared <= max_count"

// Validate rejects invalid explicit limits before a global cleanup starts.
func (l WorktreeLimits) Validate() error {
	if (l.MaxCount != nil && *l.MaxCount < 0) || (l.MaxPrepared != nil && *l.MaxPrepared < 0) ||
		(l.MaxCount != nil && l.MaxPrepared != nil && *l.MaxPrepared > *l.MaxCount) {
		return errors.New(invalidWorktreeLimits)
	}
	return nil
}

// Apply overlays the specified limits and validates the resulting policy.
func (l WorktreeLimits) Apply(policy *WorktreePolicy) error {
	if l.MaxCount != nil {
		policy.MaxCount = *l.MaxCount
	}
	if l.MaxPrepared != nil {
		policy.MaxPrepared = *l.MaxPrepared
	}
	return policy.Validate()
}

func (p WorktreePolicy) Validate() (err error) {
	defer func() { err = errs.Wrap(err, "state.invalid_policy", "state.policy", "") }()
	if p.MaxPrepared < 0 || p.MaxCount < p.MaxPrepared {
		return errors.New(invalidWorktreeLimits)
	}
	for _, path := range p.Outputs {
		if !safeRelative(path) {
			return fmt.Errorf("unsafe regenerable output: %q", path)
		}
	}
	return nil
}

func safeRelative(path string) bool {
	if path == "" || path == "." || filepath.IsAbs(path) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." || part == ".git" {
			return false
		}
	}
	return true
}

// LoadWorktreePolicy reads configuration shared by the repository's checkouts.
func LoadWorktreePolicy(ctx context.Context, repo, home string) (policy WorktreePolicy, err error) {
	defer func() { err = errs.Wrap(err, "state.policy_failed", "state.policy", repo) }()
	policy = DefaultWorktreePolicy()
	resolved, err := ResolveHome(home)
	if err != nil {
		return policy, err
	}
	directory, err := PersistentDirectory(ctx, repo, home)
	if err != nil {
		return policy, err
	}
	return worktreePolicyAt(resolved, directory)
}

func worktreePolicyAt(home, directory string) (WorktreePolicy, error) {
	policy := DefaultWorktreePolicy()
	for _, path := range []string{filepath.Join(home, "config.json"), filepath.Join(directory, "config.json")} {
		if err := overlayPolicy(path, "worktree", &policy); err != nil {
			return policy, err
		}
	}
	return policy, policy.Validate()
}

// ZeroRetentionRepositories lists configured repositories where the effective
// policy would retain no linked checkouts. This reads configuration only.
func (l WorktreeLimits) ZeroRetentionRepositories(home string) ([]string, error) {
	resolved, err := ResolveHome(home)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(resolved, "repositories")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		policy, err := worktreePolicyAt(resolved, filepath.Join(root, entry.Name()))
		if err != nil {
			return nil, err
		}
		if err := l.Apply(&policy); err != nil {
			return nil, err
		}
		if policy.MaxCount == 0 {
			keys = append(keys, entry.Name())
		}
	}
	return keys, nil
}

type WorktreeAction struct {
	Action          string   `json:"action"`
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	Path            string   `json:"path"`
	Branch          string   `json:"branch"`
	PRNumber        int      `json:"pr_number,omitempty"`
	DurationSeconds float64  `json:"durationSeconds,omitempty"`
	BinPaths        []string `json:"binPaths,omitempty"`
	EstimatedBytes  int64    `json:"estimatedBytes,omitempty"`
	LastAccessAt    float64  `json:"lastAccessAt,omitempty"`
}

func (r *WorktreeCleanReport) recordActionDuration(index int, start time.Time) {
	if index < len(r.Actions) {
		r.Actions[index].DurationSeconds = time.Since(start).Seconds()
	}
}

type WorktreeCleanReport struct {
	BeforeCount       int              `json:"before_count"`
	MaxCount          int              `json:"max_count"`
	MaxPrepared       int              `json:"max_prepared"`
	OverCount         int              `json:"over_count"`
	OverPrepared      *int             `json:"over_prepared"`
	Actions           []WorktreeAction `json:"actions"`
	Errors            []string         `json:"errors"`
	RemainingCount    int              `json:"remaining_count"`
	RemainingPrepared *int             `json:"remaining_prepared"`
	DryRun            bool             `json:"dry_run"`
}

type WorktreeCleanOptions struct {
	// AutomaticBudget limits a creation-triggered sweep. Explicit cleanup uses zero.
	AutomaticBudget time.Duration
	// Timeout is the cumulative active processing budget per worktree. Zero uses only the caller context.
	Timeout        time.Duration
	Policy         *WorktreePolicy
	DryRun         bool
	Home           string
	ProtectedPaths []string
	// SkipBusy avoids waiting for a concurrent Git lifecycle operation.
	SkipBusy bool
}

type retentionEntry struct {
	CheckoutEntry
	created   int64
	remaining time.Duration
	deadline  time.Time
	inspected bool
	prepared  bool
	excluded  bool
	removed   bool
}

// CleanWorktrees applies both limits to the same creation-time ranking.
//
// +spec=`Unknown creation times sort oldest. Protected old entries do not displace the newest retained set. Eligible checkouts are removed whole, including submodule clones; primary repositories and shared branch refs are retained.`
// +spec=Eligible checkouts are force-removed with dirty, untracked and ignored contents; environment ownership only gates partial environment release.
// +spec=Each worktree has an independent cumulative processing budget across planning and removal or environment release; time spent on other worktrees does not consume it.
// +spec=Caller cancellation stops remaining worktrees and returns confirmed actions without reporting untouched entries as failures.
// +link=component://docs/worktrees.md
func CleanWorktrees(ctx context.Context, repo string, options WorktreeCleanOptions) (result WorktreeCleanReport, err error) {
	ctx = maintenanceContext(ctx)
	defer func() { err = errs.Wrap(err, "state.cleanup_failed", "state.cleanup", repo) }()
	report := WorktreeCleanReport{Actions: []WorktreeAction{}, Errors: []string{}, DryRun: options.DryRun}
	if options.Timeout < 0 || options.AutomaticBudget < 0 {
		return report, errors.New("worktree timeout must not be negative")
	}
	caller := ctx
	if options.AutomaticBudget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, options.AutomaticBudget)
		defer cancel()
	}
	policy := options.Policy
	if policy == nil {
		loaded, err := LoadWorktreePolicy(ctx, repo, options.Home)
		if err != nil {
			return report, err
		}
		policy = &loaded
	}
	if err := policy.Validate(); err != nil {
		return report, err
	}
	report.MaxCount, report.MaxPrepared = policy.MaxCount, policy.MaxPrepared
	info, err := Checkout(ctx, repo)
	if err != nil {
		return report, err
	}
	unlock, err := topologyLease(ctx, info.CommonDir, !options.SkipBusy)
	if err != nil {
		return report, err
	}
	defer unlock()
	entries, err := ListCheckouts(ctx, repo)
	if err != nil {
		return report, err
	}
	// Only linked checkouts occupy slots. If all fit, even their creation order is irrelevant.
	linked := len(entries)
	if linked > 0 && entries[0].Primary {
		linked--
	}
	// +why=Automatic maintenance only enforces capacity. Explicit clean still reports protections and reconciles stale registrations.
	// +spec=Zero retention requires explicit cleanup. Creating a checkout never purges all siblings.
	if options.AutomaticBudget > 0 && (policy.MaxCount == 0 || linked <= policy.MaxPrepared) {
		report.OverCount = max(0, linked-policy.MaxCount)
		report.BeforeCount, report.RemainingCount = linked, linked
		return report, nil
	}
	home, err := ResolveHome(options.Home)
	if err != nil {
		return report, err
	}
	if canonical, err := filepath.EvalSymlinks(home); err == nil {
		home = canonical
	}
	var candidates []*retentionEntry
	action := func(e *retentionEntry, kind, status, reason string) {
		report.Actions = append(report.Actions, WorktreeAction{Action: kind, Status: status, Reason: reason, Path: e.Path, Branch: e.Branch})
		if lease, ok := ctx.Value(activityLeaseKey{}).(*activityLease); ok {
			report.Actions[len(report.Actions)-1].LastAccessAt = lease.record.Checkouts[Digest(e.Path)].LastAccessAt
		}
		slog.InfoContext(ctx, "worktree maintenance", "action", kind, "status", status, "path", e.Path, "reason", reason)
	}
	failure := func(e *retentionEntry, kind string, err error) {
		if ctx.Err() != nil {
			return
		}
		e.excluded = true
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", e.Path, err))
		action(e, kind, "failed", err.Error())
	}
	// Each pass charges only time spent processing this checkout, not queueing behind others.
	run := func(e *retentionEntry, fn func(context.Context)) {
		workCtx := ctx
		cancel := func() {}
		started := time.Now()
		if options.Timeout > 0 {
			e.deadline = started.Add(e.remaining)
			workCtx, cancel = context.WithDeadline(ctx, e.deadline)
		}
		defer cancel()
		fn(workCtx)
		if options.Timeout > 0 {
			e.remaining -= time.Since(started)
			if workCtx.Err() != nil && !e.excluded && !e.removed {
				failure(e, "retain", workCtx.Err())
			}
		}
	}
	// A missing directory never takes a retention slot. This also handles another
	// process finishing the deletion between discovery and Git's remove.
	retireAbsent := func(ctx context.Context, e *retentionEntry) bool {
		if e.Path == "" || ctx.Err() != nil {
			return false
		}
		if _, err := os.Lstat(e.Path); !errors.Is(err, os.ErrNotExist) {
			return false
		}
		status, reason, err := retireMissingWorktree(ctx, repo, e.CheckoutEntry, options.DryRun)
		if err != nil {
			failure(e, "remove_worktree", err)
		} else {
			action(e, "remove_worktree", status, reason)
		}
		e.removed = true
		return true
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if entry.Primary {
			continue
		}
		e := &retentionEntry{CheckoutEntry: entry, remaining: options.Timeout}
		run(e, func(ctx context.Context) {
			if retireAbsent(ctx, e) {
				return
			}
			if withinDirectory(e.Path, home) {
				e.excluded = true
				action(e, "retain", "skipped", "contains_state_home")
			} else {
				for _, path := range options.ProtectedPaths {
					if withinDirectory(e.Path, path) {
						e.excluded = true
						action(e, "retain", "skipped", "current_checkout")
						break
					}
				}
			}
			// Protected paths still participate in the newest retention window.
			// Read their creation time before deciding which older entries exceed it.
			reason := registrationProtection(info.Root, entry)
			var metadata CheckoutInfo
			var observeErr error
			if reason == "" || linked > policy.MaxPrepared {
				metadata, observeErr = worktree.RegisteredLocal(ctx, entry.Path, info.MainRoot)
				if observeErr == nil && reason == "" {
					reason, observeErr = checkoutProtection(metadata.GitDir, entry, entries)
				}
			}
			if observeErr != nil {
				if retireAbsent(ctx, e) {
					return
				}
				failure(e, "retain", observeErr)
				return
			}
			if reason != "" {
				e.excluded = true
				action(e, "retain", "skipped", reason)
			}
			// Report protections even when neither retention tier can reclaim anything.
			if linked <= policy.MaxPrepared {
				return
			}
			var data []byte
			data, observeErr = os.ReadFile(filepath.Join(metadata.GitDir, "repokit-created.json"))
			if errors.Is(observeErr, os.ErrNotExist) {
				observeErr = nil
			} else if observeErr == nil {
				var record struct {
					Version int   `json:"version"`
					Created int64 `json:"created_at"`
				}
				observeErr = json.Unmarshal(data, &record)
				if observeErr == nil && (record.Version != 1 || record.Created <= 0) {
					observeErr = errors.New("invalid creation record")
				}
				e.created = record.Created
			}
			if observeErr != nil {
				if retireAbsent(ctx, e) {
					return
				}
				failure(e, "retain", observeErr)
			}
		})
		if !e.removed {
			candidates = append(candidates, e)
			report.BeforeCount++
		}
	}
	// Hold the target directory through the last identity check and the complete mutation.
	reclaim := func(e *retentionEntry, kind string, fn func(context.Context)) {
		if e.excluded || e.Path == "" {
			return
		}
		run(e, func(ctx context.Context) {
			defer report.recordActionDuration(len(report.Actions), time.Now())
			release, err := repogit.LockDirectory(ctx, e.Path, true)
			if err != nil {
				if !retireAbsent(ctx, e) {
					failure(e, kind, err)
				}
				return
			}
			if release == nil {
				action(e, kind, "skipped", checkoutInUse)
				return
			}
			defer release()
			fn(ctx)
		})
	}
	remove := func(ctx context.Context, e *retentionEntry) {
		eligible := func() bool {
			reason, err := worktreeProtection(ctx, repo, info.Root, e.CheckoutEntry)
			if err == nil && reason == "" {
				return true
			}
			if !retireAbsent(ctx, e) {
				if err != nil {
					failure(e, "remove_worktree", err)
				} else {
					action(e, "remove_worktree", "skipped", reason)
				}
			}
			return false
		}
		if !eligible() {
			return
		}
		size, err := directoryBytes(ctx, e.Path)
		if err != nil {
			if !retireAbsent(ctx, e) {
				failure(e, "remove_worktree", err)
			}
			return
		}
		if !eligible() {
			return
		}
		if lease, ok := ctx.Value(activityLeaseKey{}).(*activityLease); ok {
			if err := lease.owned(); err != nil {
				failure(e, "remove_worktree", err)
				return
			}
		}
		if !options.DryRun {
			// Eligibility belongs to this service; Git removes the entire checkout
			// and its registration. One force allows submodules but preserves locks.
			if ctx.Err() != nil {
				return
			}
			// +why=Git removal has no resumable Depot journal. Keep the caller and per-worktree limits once removal starts.
			removeCtx := caller
			if !e.deadline.IsZero() {
				var cancel context.CancelFunc
				removeCtx, cancel = context.WithDeadline(caller, e.deadline)
				defer cancel()
			}
			result := command.Run(removeCtx, repo, 30*time.Second, "worktree", "remove", "--force", "--", e.Path)
			if result.Err != nil {
				if !retireAbsent(ctx, e) {
					failure(e, "remove_worktree", result.Err)
				}
				return
			}
		}
		e.removed = true
		status := "completed"
		if options.DryRun {
			status = "planned"
		}
		action(e, "remove_worktree", status, "max_count")
		report.Actions[len(report.Actions)-1].EstimatedBytes = size
	}
	if len(candidates) > policy.MaxPrepared {
		slices.SortFunc(candidates, func(a, b *retentionEntry) int {
			if a.created < b.created {
				return -1
			}
			if a.created > b.created {
				return 1
			}
			return strings.Compare(a.Path, b.Path)
		})
	}
	// +spec=Both windows count all linked checkouts, including unprepared and protected entries.
	removeEnd := max(0, len(candidates)-policy.MaxCount)
	releaseEnd := max(0, len(candidates)-policy.MaxPrepared)
	for _, e := range candidates[:removeEnd] {
		if ctx.Err() != nil {
			break
		}
		reclaim(e, "remove_worktree", func(ctx context.Context) { remove(ctx, e) })
	}
	for _, e := range candidates[removeEnd:releaseEnd] {
		if ctx.Err() != nil {
			break
		}
		reclaim(e, "release_environment", func(ctx context.Context) {
			reason, err := worktreeProtection(ctx, repo, info.Root, e.CheckoutEntry)
			if err != nil {
				failure(e, "release_environment", err)
				return
			}
			if reason != "" {
				action(e, "release_environment", "skipped", reason)
				return
			}
			roots, release, err := lockDepotCheckouts(ctx, e.Path)
			if err != nil {
				failure(e, "inspect_environment", err)
				return
			}
			defer release()
			directories, err := checkoutEnvironments(ctx, roots, nil, !options.DryRun)
			if err != nil {
				failure(e, "inspect_environment", err)
				return
			}
			e.inspected = true
			e.prepared = len(directories) > 0
			if !e.prepared {
				return
			}
			reason, err = worktreeProtection(ctx, repo, info.Root, e.CheckoutEntry)
			if err != nil {
				failure(e, "release_environment", err)
				return
			}
			if reason != "" {
				action(e, "release_environment", "skipped", reason)
				return
			}
			if lease, ok := ctx.Value(activityLeaseKey{}).(*activityLease); ok {
				if err := lease.owned(); err != nil {
					failure(e, "release_environment", err)
					return
				}
			}
			var size int64
			var paths []string
			e.prepared = false
			for _, bin := range directories {
				if ctx.Err() != nil {
					e.prepared = true
					break
				}
				if bin.skipReason != "" {
					action(e, "release_environment", "skipped", bin.skipReason)
					report.Actions[len(report.Actions)-1].BinPaths = []string{bin.path}
					continue
				}
				bytes, err := releaseBin(ctx, bin, options.DryRun)
				if err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", bin.path, err))
					action(e, "release_environment", "failed", err.Error())
					report.Actions[len(report.Actions)-1].BinPaths = []string{bin.path}
					e.prepared = true
					continue
				}
				size += bytes
				paths = append(paths, bin.path)
			}
			if len(paths) > 0 {
				status := "completed"
				if options.DryRun {
					status = "planned"
				}
				action(e, "release_environment", status, "max_prepared")
				record := &report.Actions[len(report.Actions)-1]
				record.EstimatedBytes = size
				record.BinPaths = paths
			}
		})
	}
	known := true
	countPrepared := 0
	for _, e := range candidates {
		if !e.removed {
			report.RemainingCount++
			if !e.inspected || e.excluded {
				known = false
			}
			if e.prepared {
				countPrepared++
			}
		}
	}
	report.OverCount = max(0, report.RemainingCount-policy.MaxCount)
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if known {
		over := max(0, countPrepared-policy.MaxPrepared)
		report.OverPrepared = &over
		report.RemainingPrepared = &countPrepared
	}
	changed := false
	for _, a := range report.Actions {
		changed = changed || (a.Action == "remove_worktree" && a.Status == "completed")
	}
	if !options.DryRun && !changed && options.AutomaticBudget == 0 {
		// A previous removal may have completed in Git before publishing Home.
		directory, err := PersistentDirectory(ctx, repo, home)
		if err != nil {
			return report, err
		}
		stored, err := os.ReadDir(filepath.Join(directory, "clones", Digest(info.CommonDir), "checkouts"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return report, err
		}
		live := map[string]bool{}
		for _, entry := range entries {
			live[Digest(entry.Path)] = true
		}
		for _, record := range stored {
			if record.IsDir() && !live[record.Name()] {
				changed = true
				break
			}
		}
	}
	if !options.DryRun && changed {
		if _, err := Observe(ctx, repo, options.Home, true); err != nil {
			report.Errors = append(report.Errors, "repository observation: "+err.Error())
		}
	}
	return report, nil
}

// retireMissingWorktree runs under the clone lifecycle lock. Recheck Git identity
// and the missing directory immediately before targeting the registration without force.
func retireMissingWorktree(ctx context.Context, repo string, entry CheckoutEntry, dry bool) (string, string, error) {
	entries, err := ListCheckouts(ctx, repo)
	if err != nil {
		return "", "", err
	}
	for _, live := range entries {
		if live.Path != entry.Path {
			continue
		}
		if live.Locked {
			return "skipped", "locked", nil
		}
		if live.Primary || !live.Prunable || live.Branch != entry.Branch || live.SHA != entry.SHA {
			return "skipped", "checkout_identity_changed", nil
		}
		if _, err := os.Lstat(live.Path); !errors.Is(err, os.ErrNotExist) {
			return "skipped", "checkout_identity_changed", err
		}
		if dry {
			return "planned", "missing_checkout", nil
		}
		if lease, ok := ctx.Value(activityLeaseKey{}).(*activityLease); ok {
			if err := lease.owned(); err != nil {
				return "", "", err
			}
		}
		if _, err := worktreeQuery(ctx, repo, "worktree", "remove", "--", live.Path); err != nil {
			// A concurrent removal is already successful. Other Git errors remain visible.
			latest, queryErr := ListCheckouts(ctx, repo)
			if queryErr != nil || slices.ContainsFunc(latest, func(row CheckoutEntry) bool { return row.Path == live.Path }) {
				return "", "", err
			}
		}
		return "completed", "missing_checkout", nil
	}
	if dry {
		return "skipped", "already_absent", nil
	}
	return "completed", "already_absent", nil
}

func worktreeQuery(ctx context.Context, repo string, args ...string) (string, error) {
	result := command.Run(ctx, repo, 5*time.Second, args...)
	return result.Stdout, result.Err
}

func worktreeProtection(ctx context.Context, repo, current string, entry CheckoutEntry) (string, error) {
	if reason := registrationProtection(current, entry); reason != "" {
		return reason, nil
	}
	entries, err := ListCheckouts(ctx, repo)
	if err != nil {
		return "", err
	}
	if !slices.Contains(entries, entry) {
		return "checkout_identity_changed", nil
	}
	// Resolve again with native Git under the mutation lock, independent of planning.
	info, err := worktree.Local(ctx, entry.Path)
	if err != nil {
		return "", err
	}
	return checkoutProtection(info.GitDir, entry, entries)
}

func registrationProtection(current string, entry CheckoutEntry) string {
	if entry.Path == "" || entry.Primary || entry.Path == current {
		return "primary_or_current_checkout"
	}
	if entry.Branch == "" {
		return "detached_checkout"
	}
	return ""
}

func checkoutProtection(gitDir string, entry CheckoutEntry, entries []CheckoutEntry) (string, error) {
	for _, name := range []string{"locked", "index.lock", "MERGE_HEAD", "rebase-merge", "rebase-apply"} {
		_, err := os.Lstat(filepath.Join(gitDir, name))
		if err == nil {
			if name == "locked" {
				return "locked", nil
			}
			return "git_operation_in_progress", nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	for _, other := range entries {
		if other.Path != entry.Path && withinDirectory(entry.Path, other.Path) {
			return "nested_checkout", nil
		}
	}
	return "", nil
}

func withinDirectory(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
