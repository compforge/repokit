package pr

import "context"

type Commit struct {
	SHA   string `json:"sha"`
	Title string `json:"title"`
}
type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	URL        string `json:"url,omitempty"`
}

type DetailReader interface {
	Commits(context.Context, PullRequest) ([]Commit, error)
	Checks(context.Context, PullRequest) ([]Check, error)
}
