package forge

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/forge/pr"
	repostate "github.com/compforge/repokit/toolkit/go/state"
)

type DetailOptions struct{ Commits, Checks bool }
type PullRequestDetails struct {
	PullRequest
	Commits *[]pr.Commit `json:"commits,omitempty"`
	Checks  *[]pr.Check  `json:"checks,omitempty"`
}

type detailRevision struct {
	Head   string `json:"head"`
	Source string `json:"source,omitempty"`
	Base   string `json:"base,omitempty"`
	Target string `json:"target,omitempty"`
}
type detailRecord[T any] struct {
	Revision   detailRevision `json:"revision"`
	ObservedAt time.Time      `json:"observedAt"`
	Items      []T            `json:"items"`
}

// LoadDetails shares point observations with Load. Requested empty sections serialize as arrays.
// +spec=`Checks age independently of metadata. Commit membership depends on both sides of the PR, including retargeting at an unchanged head.`
func (c *Client) LoadDetails(ctx context.Context, repository string, number int, maxAge time.Duration, options DetailOptions) (result PullRequestDetails, err error) {
	defer func() { err = errs.Wrap(err, "forge.load_failed", "forge.load_details", repository) }()
	row, err := c.Load(ctx, repository, number, maxAge)
	if err != nil {
		return result, err
	}
	result.PullRequest = row
	if !options.Commits && !options.Checks {
		return result, nil
	}
	if row.SHA == "" {
		return result, errors.New("PR head SHA unavailable")
	}
	_, path, connection := c.observationLocation(row.Key)
	directory := filepath.Join(filepath.Dir(path), "details")
	reader := c.prProvider(nil)
	head := detailRevision{Head: row.SHA, Source: row.SourceRepository.Path}
	if options.Commits {
		revision := head
		revision.Base = row.BaseSHA
		revision.Target = row.TargetBranch
		result.Commits, err = loadSection(ctx, filepath.Join(directory, "commits", connection+".json"), revision, maxAge, row.BaseSHA != "", func() ([]pr.Commit, error) { return reader.Commits(ctx, row) })
		if err != nil {
			return result, err
		}
	}
	if options.Checks {
		result.Checks, err = loadSection(ctx, filepath.Join(directory, "checks", connection+".json"), head, maxAge, false, func() ([]pr.Check, error) { return reader.Checks(ctx, row) })
	}
	return result, err
}

func loadSection[T any](ctx context.Context, path string, revision detailRevision, maxAge time.Duration, fixed bool, fetch func() ([]T, error)) (*[]T, error) {
	var record detailRecord[T]
	err := repostate.WithLock(ctx, path, func(owned func() error) error {
		found, err := repostate.Read(path, &record)
		if err != nil {
			return err
		}
		age := time.Since(record.ObservedAt)
		if found && record.Revision == revision && record.Items != nil && maxAge > 0 && (fixed || (age >= 0 && age < maxAge)) {
			return nil
		}
		items, err := fetch()
		if err != nil {
			return err
		}
		record = detailRecord[T]{Revision: revision, ObservedAt: time.Now().UTC(), Items: items}
		return repostate.Write(path, record, owned)
	})
	if err != nil {
		return nil, err
	}
	return &record.Items, nil
}
