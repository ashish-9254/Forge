package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// FindProjectByRepo finds the project that owns a GitHub repository (owner/name), ignoring case.
func (s *Store) FindProjectByRepo(ctx context.Context, repo string) (Project, error) {
	p, err := scanProject(s.q.QueryRow(ctx, projectSelect+` where lower(p.github_repo) = lower($1)`, strings.TrimSpace(repo)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("find the project of repository %q: %w", repo, err)
	}
	return p, nil
}

// FindPullRequest finds a project's pull request by its GitHub number.
func (s *Store) FindPullRequest(ctx context.Context, projectID string, number int) (PullRequest, error) {
	var pr PullRequest
	err := s.q.QueryRow(ctx, `
		select id::text, task_id::text, project_id::text, number, url, title, coalesce(branch, ''), state, head_sha
		from pull_requests where project_id = $1::uuid and number = $2`, projectID, number).
		Scan(&pr.ID, &pr.TaskID, &pr.ProjectID, &pr.Number, &pr.URL, &pr.Title, &pr.Branch, &pr.State, &pr.HeadSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return PullRequest{}, ErrNotFound
	}
	if err != nil {
		return PullRequest{}, fmt.Errorf("find pull request %d: %w", number, err)
	}
	return pr, nil
}

// InsertPullRequest links a new pull request to a task.
func (s *Store) InsertPullRequest(ctx context.Context, pr PullRequest) error {
	_, err := s.q.Exec(ctx, `
		insert into pull_requests (id, task_id, project_id, number, url, title, branch, state, head_sha)
		values ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, nullif($7::text, ''), $8, $9)`,
		pr.ID, pr.TaskID, pr.ProjectID, pr.Number, pr.URL, pr.Title, pr.Branch, pr.State, pr.HeadSHA)
	if err != nil {
		return fmt.Errorf("link pull request %d: %w", pr.Number, err)
	}
	return nil
}

// UpdatePullRequest saves what can change about a linked pull request. Its task never changes.
func (s *Store) UpdatePullRequest(ctx context.Context, pr PullRequest) error {
	tag, err := s.q.Exec(ctx, `
		update pull_requests
		set url = $2, title = $3, branch = nullif($4::text, ''), state = $5, head_sha = $6, updated_at = now()
		where id = $1::uuid`, pr.ID, pr.URL, pr.Title, pr.Branch, pr.State, pr.HeadSHA)
	if err != nil {
		return fmt.Errorf("update pull request %d: %w", pr.Number, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
