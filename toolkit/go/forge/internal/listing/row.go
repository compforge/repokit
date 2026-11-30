// Package listing describes the metadata actually supplied by a Forge list response.
package listing

import (
	"context"
	"encoding/json"

	"github.com/compforge/repokit/toolkit/go/forge/pr"
)

type Publish func(context.Context, pr.PullRequest, Fields) error

type Fields struct {
	Lifecycle, Title, Body, Draft, Head, SourceBranch, TargetBranch, SourceRepository, MergedAt, MergeCommit, Base bool
}

func Present(row map[string]json.RawMessage, key string) bool { return row[key] != nil }

// Apply retains facts omitted by a list response. Completeness belongs to this
// observation alone so omitted mutable fields cannot acquire a fresh timestamp.
func (f Fields) Apply(row, prior pr.PullRequest) (pr.PullRequest, bool) {
	complete := f.Lifecycle && f.Title && f.Body && f.Draft && f.Head && f.SourceBranch && f.TargetBranch && f.SourceRepository
	if !f.Title {
		row.Title = prior.Title
	}
	if !f.Body {
		row.Body = prior.Body
	}
	if !f.Draft {
		row.Draft = prior.Draft
	}
	if !f.Head {
		row.SHA = prior.SHA
	}
	if !f.SourceBranch {
		row.SourceBranch = prior.SourceBranch
	}
	if !f.TargetBranch {
		row.TargetBranch = prior.TargetBranch
	}
	if !f.SourceRepository {
		row.SourceRepository = prior.SourceRepository
	}
	if !f.Base && prior.BaseSHA != "" && row.SHA == prior.SHA && row.TargetBranch == prior.TargetBranch {
		row.BaseSHA = prior.BaseSHA
		complete = false
	}
	if row.State == "merged" {
		complete = complete && f.MergedAt && f.MergeCommit
		if !f.MergedAt {
			row.MergedAt = prior.MergedAt
		}
		if !f.MergeCommit {
			row.MergeCommitSHA = prior.MergeCommitSHA
		}
	}
	return row, complete
}
