package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ProjectUpdate lists the fields to change. A nil field is left as it is. For description,
// GitHub repository and lead, an empty string clears the field.
type ProjectUpdate struct {
	Name, Description, GithubRepo, LeadID, Status *string
}

// UpdateProject changes the given fields of a project and returns the project as it is now.
func (s *Store) UpdateProject(ctx context.Context, id string, u ProjectUpdate) (Project, error) {
	p, err := scanProject(s.q.QueryRow(ctx, `
		update projects set
			name        = coalesce($2::text, name),
			description = case when $3::text is null then description else nullif($3::text, '') end,
			github_repo = case when $4::text is null then github_repo else nullif($4::text, '') end,
			lead_id     = case when $5::text is null then lead_id else nullif($5::text, '')::uuid end,
			status      = coalesce($6::text, status),
			updated_at  = now()
		where id = $1::uuid
		returning id::text, key, name, coalesce(description, ''), coalesce(github_repo, ''),
		          coalesce(lead_id::text, ''), status, created_at, updated_at`,
		id, u.Name, u.Description, u.GithubRepo, u.LeadID, u.Status))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "projects_github_repo_key" {
			return Project{}, ErrRepoTaken
		}
		return Project{}, fmt.Errorf("update project %s: %w", id, err)
	}
	return p, nil
}
