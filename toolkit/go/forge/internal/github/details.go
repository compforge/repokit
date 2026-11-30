package github

import (
	"context"
	"errors"
	"strings"

	"github.com/compforge/repokit/toolkit/go/forge/pr"
)

type connectionPage[T any] struct {
	Nodes    []T
	PageInfo *pageInfo
}

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}

func pages[T any](load func(*string) (*connectionPage[T], error)) ([]T, error) {
	result := []T{}
	var cursor *string
	seen := map[string]bool{}
	for page := 0; page < 100; page++ {
		data, err := load(cursor)
		if err != nil {
			return nil, err
		}
		if data == nil || data.Nodes == nil || data.PageInfo == nil {
			return nil, errors.New("incomplete GitHub connection")
		}
		result = append(result, data.Nodes...)
		if !data.PageInfo.HasNextPage {
			return result, nil
		}
		next := data.PageInfo.EndCursor
		if next == "" || seen[next] {
			return nil, errors.New("invalid GitHub pagination cursor")
		}
		seen[next] = true
		cursor = &next
	}
	return nil, errors.New("GitHub PR details exceed 100 pages")
}

func (c *PullRequests) detailQuery(ctx context.Context, row pr.PullRequest, query string, cursor *string, out any) error {
	owner, name, ok := strings.Cut(row.Key.Repository.Path, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return errors.New("invalid GitHub repository")
	}
	return graphql(ctx, c.Connection, query, map[string]any{"owner": owner, "name": name, "number": row.Key.Number, "cursor": cursor}, out, false)
}

func (c *PullRequests) Commits(ctx context.Context, row pr.PullRequest) ([]pr.Commit, error) {
	const query = `query PullRequestCommits($owner:String!,$name:String!,$number:Int!,$cursor:String){
 repository(owner:$owner,name:$name){pullRequest(number:$number){headRefOid baseRefOid baseRefName
 commits(first:100,after:$cursor){nodes{commit{oid messageHeadline}} pageInfo{hasNextPage endCursor}}}}}`
	type node struct {
		Commit struct{ OID, MessageHeadline string }
	}
	base := row.BaseSHA
	nodes, err := pages(func(cursor *string) (*connectionPage[node], error) {
		var data struct {
			Repository struct {
				PullRequest struct {
					HeadRefOID, BaseRefOID, BaseRefName string
					Commits                             *connectionPage[node]
				}
			}
		}
		if err := c.detailQuery(ctx, row, query, cursor, &data); err != nil {
			return nil, err
		}
		response := data.Repository.PullRequest
		if response.HeadRefOID != row.SHA || response.BaseRefName != row.TargetBranch || response.BaseRefOID == "" || (base != "" && base != response.BaseRefOID) {
			return nil, errors.New("PR revision changed while reading commits")
		}
		base = response.BaseRefOID
		return response.Commits, nil
	})
	if err != nil {
		return nil, err
	}
	items := make([]pr.Commit, 0, len(nodes))
	for _, n := range nodes {
		if n.Commit.OID == "" {
			return nil, errors.New("GitHub commit missing oid")
		}
		items = append(items, pr.Commit{SHA: n.Commit.OID, Title: n.Commit.MessageHeadline})
	}
	return items, nil
}

func (c *PullRequests) Checks(ctx context.Context, row pr.PullRequest) ([]pr.Check, error) {
	const query = `query PullRequestChecks($owner:String!,$name:String!,$number:Int!,$cursor:String){
 repository(owner:$owner,name:$name){pullRequest(number:$number){commits(last:1){nodes{commit{oid
 statusCheckRollup{contexts(first:100,after:$cursor){pageInfo{hasNextPage endCursor} nodes{
 ... on CheckRun{name status conclusion detailsUrl} ... on StatusContext{context state targetUrl}
 }}}}}}}}}`
	type node struct{ Name, Status, Conclusion, DetailsURL, Context, State, TargetURL string }
	nodes, err := pages(func(cursor *string) (*connectionPage[node], error) {
		var data struct {
			Repository struct {
				PullRequest struct {
					Commits struct {
						Nodes []struct {
							Commit struct {
								OID               string
								StatusCheckRollup *struct{ Contexts *connectionPage[node] }
							}
						}
					}
				}
			}
		}
		if err := c.detailQuery(ctx, row, query, cursor, &data); err != nil {
			return nil, err
		}
		heads := data.Repository.PullRequest.Commits.Nodes
		if len(heads) != 1 || heads[0].Commit.OID != row.SHA {
			return nil, errors.New("PR head changed while reading checks")
		}
		rollup := heads[0].Commit.StatusCheckRollup
		if rollup == nil {
			if cursor != nil {
				return nil, errors.New("GitHub check rollup disappeared while reading pages")
			}
			return &connectionPage[node]{Nodes: []node{}, PageInfo: &pageInfo{}}, nil
		}
		return rollup.Contexts, nil
	})
	if err != nil {
		return nil, err
	}
	items := make([]pr.Check, 0, len(nodes))
	for _, n := range nodes {
		check := pr.Check{Name: n.Name, Status: n.Status, Conclusion: n.Conclusion, URL: n.DetailsURL}
		if n.Context != "" {
			check = pr.Check{Name: n.Context, Status: n.State, URL: n.TargetURL}
		}
		if check.Name == "" || check.Status == "" {
			return nil, errors.New("incomplete GitHub check")
		}
		items = append(items, check)
	}
	return items, nil
}
