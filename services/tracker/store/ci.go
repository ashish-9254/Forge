package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const pullRequestSelect = `
	select id::text, task_id::text, project_id::text, number, url, title, coalesce(branch, ''), state, head_sha
	from pull_requests`

func scanPullRequest(r scanner) (PullRequest, error) {
	var pr PullRequest
	err := r.Scan(&pr.ID, &pr.TaskID, &pr.ProjectID, &pr.Number, &pr.URL, &pr.Title, &pr.Branch, &pr.State, &pr.HeadSHA)
	return pr, err
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// FindPullRequestsForRun returns the project's pull requests a workflow run belongs to: the ones
// with the given numbers (what GitHub lists for the run), or, when there are none, the live ones
// whose head commit is the run's commit.
func (s *Store) FindPullRequestsForRun(ctx context.Context, projectID string, numbers []int, headSHA string) ([]PullRequest, error) {
	query := pullRequestSelect + ` where project_id = $1::uuid and number = any($2::int[]) order by number`
	args := []any{projectID, numbers}
	if len(numbers) == 0 {
		query = pullRequestSelect + ` where project_id = $1::uuid and head_sha = $2 and state in ('draft', 'open', 'ready') order by number`
		args = []any{projectID, headSHA}
	}
	rows, err := s.q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("find the pull requests of a workflow run: %w", err)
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

// CiRun is one run of a workflow on one commit of a pull request.
type CiRun struct {
	ID, PullRequestID, HeadSHA, Workflow, Status, Conclusion, RunURL string
	StartedAt, FinishedAt                                            time.Time // zero when unknown
}

// FindCiRun finds the run of a workflow on a commit of a pull request. ErrNotFound when there is none.
func (s *Store) FindCiRun(ctx context.Context, pullRequestID, headSHA, workflow string) (CiRun, error) {
	var r CiRun
	var started, finished *time.Time
	err := s.q.QueryRow(ctx, `
		select id::text, pull_request_id::text, head_sha, workflow, status, coalesce(conclusion, ''), coalesce(run_url, ''), started_at, finished_at
		from ci_runs
		where pull_request_id = $1::uuid and head_sha = $2 and workflow = $3
		order by started_at desc nulls last, id
		limit 1`, pullRequestID, headSHA, workflow).
		Scan(&r.ID, &r.PullRequestID, &r.HeadSHA, &r.Workflow, &r.Status, &r.Conclusion, &r.RunURL, &started, &finished)
	if errors.Is(err, pgx.ErrNoRows) {
		return CiRun{}, ErrNotFound
	}
	if err != nil {
		return CiRun{}, fmt.Errorf("find the %s run of pull request %s: %w", workflow, pullRequestID, err)
	}
	if started != nil {
		r.StartedAt = *started
	}
	if finished != nil {
		r.FinishedAt = *finished
	}
	return r, nil
}

func (s *Store) InsertCiRun(ctx context.Context, r CiRun) error {
	_, err := s.q.Exec(ctx, `
		insert into ci_runs (id, pull_request_id, head_sha, workflow, status, conclusion, run_url, started_at, finished_at)
		values ($1::uuid, $2::uuid, $3, $4, $5, nullif($6::text, ''), nullif($7::text, ''), $8, $9)`,
		r.ID, r.PullRequestID, r.HeadSHA, r.Workflow, r.Status, r.Conclusion, r.RunURL, nullTime(r.StartedAt), nullTime(r.FinishedAt))
	if err != nil {
		return fmt.Errorf("save the %s run of pull request %s: %w", r.Workflow, r.PullRequestID, err)
	}
	return nil
}

// UpdateCiRun saves a run's progress. A start time that is unknown keeps the one already stored.
func (s *Store) UpdateCiRun(ctx context.Context, r CiRun) error {
	tag, err := s.q.Exec(ctx, `
		update ci_runs
		set status = $2, conclusion = nullif($3::text, ''), run_url = nullif($4::text, ''),
		    started_at = coalesce($5, started_at), finished_at = $6
		where id = $1::uuid`,
		r.ID, r.Status, r.Conclusion, r.RunURL, nullTime(r.StartedAt), nullTime(r.FinishedAt))
	if err != nil {
		return fmt.Errorf("update run %s: %w", r.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// PrReview is the AI review of one commit of a pull request.
type PrReview struct {
	ID, PullRequestID, HeadSHA, Summary, ReviewURL string
	NotesCount                                     int
}

// InsertPrReview stores a review unless the pull request already has one with the same URL. It
// reports whether a row was added.
func (s *Store) InsertPrReview(ctx context.Context, r PrReview) (bool, error) {
	tag, err := s.q.Exec(ctx, `
		insert into pr_reviews (id, pull_request_id, head_sha, summary, notes_count, review_url)
		select $1::uuid, $2::uuid, $3::text, $4::text, $5::int, $6::text
		where not exists (select 1 from pr_reviews where pull_request_id = $2::uuid and review_url = $6::text)`,
		r.ID, r.PullRequestID, r.HeadSHA, r.Summary, r.NotesCount, r.ReviewURL)
	if err != nil {
		return false, fmt.Errorf("save the review of pull request %s: %w", r.PullRequestID, err)
	}
	return tag.RowsAffected() == 1, nil
}
