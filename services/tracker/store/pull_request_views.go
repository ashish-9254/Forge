package store

import (
	"context"
	"fmt"
	"time"
)

// PullRequestsOfTask returns every pull request of a task. Live ones (draft, open, ready) come
// first, then merged and closed ones; within each group the most recently updated comes first.
func (s *Store) PullRequestsOfTask(ctx context.Context, taskID string) ([]PullRequest, error) {
	rows, err := s.q.Query(ctx, pullRequestSelect+`
		where task_id = $1::uuid
		order by (state in ('draft', 'open', 'ready')) desc, updated_at desc, created_at desc, id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("list the pull requests of task %s: %w", taskID, err)
	}
	defer rows.Close()
	var out []PullRequest
	for rows.Next() {
		pr, err := scanPullRequest(rows)
		if err != nil {
			return nil, fmt.Errorf("read pull request: %w", err)
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

// LatestCiRuns returns, for each pull request, its most recent run of each workflow, ci first,
// keyed by pull request id. A pull request with no runs is missing from the result.
func (s *Store) LatestCiRuns(ctx context.Context, pullRequestIDs []string) (map[string][]CiRun, error) {
	out := make(map[string][]CiRun, len(pullRequestIDs))
	if len(pullRequestIDs) == 0 {
		return out, nil
	}
	rows, err := s.q.Query(ctx, `
		select distinct on (pull_request_id, workflow)
		       id::text, pull_request_id::text, head_sha, workflow, status, coalesce(conclusion, ''), coalesce(run_url, ''), started_at, finished_at
		from ci_runs
		where pull_request_id = any($1::uuid[])
		order by pull_request_id, workflow desc, started_at desc nulls last, id`, pullRequestIDs)
	if err != nil {
		return nil, fmt.Errorf("read the latest runs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r CiRun
		var started, finished *time.Time
		if err := rows.Scan(&r.ID, &r.PullRequestID, &r.HeadSHA, &r.Workflow, &r.Status, &r.Conclusion, &r.RunURL, &started, &finished); err != nil {
			return nil, fmt.Errorf("read run: %w", err)
		}
		if started != nil {
			r.StartedAt = *started
		}
		if finished != nil {
			r.FinishedAt = *finished
		}
		out[r.PullRequestID] = append(out[r.PullRequestID], r)
	}
	return out, rows.Err()
}

// StoredReview is a review as it is read back.
type StoredReview struct {
	PrReview
	CreatedAt time.Time
}

// LatestReviews returns each pull request's most recent AI review, keyed by pull request id.
func (s *Store) LatestReviews(ctx context.Context, pullRequestIDs []string) (map[string]StoredReview, error) {
	out := make(map[string]StoredReview, len(pullRequestIDs))
	if len(pullRequestIDs) == 0 {
		return out, nil
	}
	rows, err := s.q.Query(ctx, `
		select distinct on (pull_request_id)
		       id::text, pull_request_id::text, head_sha, summary, notes_count, coalesce(review_url, ''), created_at
		from pr_reviews
		where pull_request_id = any($1::uuid[])
		order by pull_request_id, created_at desc, id`, pullRequestIDs)
	if err != nil {
		return nil, fmt.Errorf("read the latest reviews: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r StoredReview
		if err := rows.Scan(&r.ID, &r.PullRequestID, &r.HeadSHA, &r.Summary, &r.NotesCount, &r.ReviewURL, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("read review: %w", err)
		}
		out[r.PullRequestID] = r
	}
	return out, rows.Err()
}
