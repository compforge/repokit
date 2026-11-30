package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/compforge/repokit/toolkit/go/forge/internal/transport"
	"github.com/compforge/repokit/toolkit/go/forge/pr"
)

func readPages[T any](ctx context.Context, client *transport.Client, path string) ([]T, error) {
	result := []T{}
	for page := 1; page <= 100; page++ {
		var rows []T
		if err := client.Request(ctx, "GET", fmt.Sprintf("%s?per_page=100&page=%d", path, page), nil, &rows); err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, errors.New("incomplete GitLab detail page")
		}
		result = append(result, rows...)
		if len(rows) < 100 {
			return result, nil
		}
	}
	return nil, errors.New("GitLab PR details exceed 100 pages")
}

func (c *PullRequests) Commits(ctx context.Context, row pr.PullRequest) ([]pr.Commit, error) {
	type commit struct{ ID, Title string }
	rows, err := readPages[commit](ctx, c.Connection, c.Connection.PRPath(row.Key.Repository.Path, row.Key.Number)+"/commits")
	if err != nil {
		return nil, err
	}
	latest, err := c.Get(ctx, row.Key.Repository.Path, row.Key.Number)
	if err != nil {
		return nil, err
	}
	if latest.SHA != row.SHA || latest.TargetBranch != row.TargetBranch || (row.BaseSHA != "" && latest.BaseSHA != row.BaseSHA) {
		return nil, errors.New("MR revision changed while reading commits")
	}
	items := make([]pr.Commit, 0, len(rows))
	for _, item := range rows {
		if item.ID == "" {
			return nil, errors.New("GitLab commit missing id")
		}
		items = append(items, pr.Commit{SHA: item.ID, Title: item.Title})
	}
	return items, nil
}
func (c *PullRequests) Checks(ctx context.Context, row pr.PullRequest) ([]pr.Check, error) {
	if row.SourceRepository.Path == "" {
		return nil, errors.New("MR source repository unavailable for commit statuses")
	}
	type status struct {
		Name, Status string
		URL          string `json:"target_url"`
	}
	path := c.Connection.RepositoryPath(row.SourceRepository.Path) + "/repository/commits/" + url.PathEscape(row.SHA) + "/statuses"
	rows, err := readPages[status](ctx, c.Connection, path)
	if err != nil {
		return nil, err
	}
	items := make([]pr.Check, 0, len(rows))
	for _, item := range rows {
		if item.Name == "" || item.Status == "" {
			return nil, errors.New("incomplete GitLab commit status")
		}
		items = append(items, pr.Check{Name: item.Name, Status: item.Status, URL: item.URL})
	}
	return items, nil
}
