package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PullRequest is a pull request linked to a task.
type PullRequest struct {
	ID, TaskID, ProjectID, URL, Title, Branch, State, HeadSHA string
	Number                                                    int
}

// CurrentPullRequest returns the task's current pull request: the most recently updated one that
// is still draft, open or ready. Merged and closed ones are history. ErrNotFound when there is none.
func (s *Store) CurrentPullRequest(ctx context.Context, taskID string) (PullRequest, error) {
	var pr PullRequest
	err := s.q.QueryRow(ctx, `
		select id::text, task_id::text, project_id::text, number, url, title, coalesce(branch, ''), state, head_sha
		from pull_requests
		where task_id = $1::uuid and state in ('draft', 'open', 'ready')
		order by updated_at desc, created_at desc, id
		limit 1`, taskID).Scan(&pr.ID, &pr.TaskID, &pr.ProjectID, &pr.Number, &pr.URL, &pr.Title, &pr.Branch, &pr.State, &pr.HeadSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return PullRequest{}, ErrNotFound
	}
	if err != nil {
		return PullRequest{}, fmt.Errorf("find the current pull request of task %s: %w", taskID, err)
	}
	return pr, nil
}

// HasReviewFor says whether a review already exists for this pull request at this commit.
func (s *Store) HasReviewFor(ctx context.Context, pullRequestID, headSHA string) (bool, error) {
	var found bool
	err := s.q.QueryRow(ctx, `
		select exists (select 1 from pr_reviews where pull_request_id = $1::uuid and head_sha = $2)`,
		pullRequestID, headSHA).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("look for a review of pull request %s: %w", pullRequestID, err)
	}
	return found, nil
}
