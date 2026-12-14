package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrKeyTaken  = errors.New("the project key is already used")
	ErrRepoTaken = errors.New("the GitHub repository is already linked to another project")
)

// Project is a row of the projects table. Optional text fields are empty when not set.
type Project struct {
	ID          string
	Key         string
	Name        string
	Description string
	GithubRepo  string
	LeadID      string // a member in Identity; empty when there is no lead
	Status      string // active or archived
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

const projectSelect = `
	select p.id::text, p.key, p.name, coalesce(p.description, ''), coalesce(p.github_repo, ''),
	       coalesce(p.lead_id::text, ''), p.status, p.created_at, p.updated_at
	from projects p`

type scanner interface{ Scan(dest ...any) error }

func scanProject(r scanner) (Project, error) {
	var p Project
	err := r.Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.GithubRepo, &p.LeadID, &p.Status, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// InsertProject creates an active project and returns it with its database-set fields.
func (s *Store) InsertProject(ctx context.Context, p Project) (Project, error) {
	err := s.q.QueryRow(ctx, `
		insert into projects (id, key, name, description, github_repo, lead_id)
		values ($1::uuid, $2, $3, nullif($4, ''), nullif($5, ''), nullif($6, '')::uuid)
		returning status, created_at, updated_at`,
		p.ID, p.Key, p.Name, p.Description, p.GithubRepo, p.LeadID,
	).Scan(&p.Status, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique violation
			switch pgErr.ConstraintName {
			case "projects_key_key":
				return Project{}, ErrKeyTaken
			case "projects_github_repo_key":
				return Project{}, ErrRepoTaken
			}
		}
		return Project{}, fmt.Errorf("create project %q: %w", p.Key, err)
	}
	return p, nil
}

// FindProject looks a project up by id or by key (any case, spaces ignored).
func (s *Store) FindProject(ctx context.Context, ref string) (Project, error) {
	ref = strings.TrimSpace(ref)
	var row pgx.Row
	if id, err := uuid.Parse(ref); err == nil {
		row = s.q.QueryRow(ctx, projectSelect+` where p.id = $1::uuid`, id.String())
	} else {
		row = s.q.QueryRow(ctx, projectSelect+` where p.key = $1`, strings.ToUpper(ref))
	}
	p, err := scanProject(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("find project %q: %w", ref, err)
	}
	return p, nil
}

// ListProjects returns projects ordered by key. With all = true it returns every project
// (for admins); otherwise only those the member belongs to. status filters when not empty.
func (s *Store) ListProjects(ctx context.Context, memberID string, all bool, status string) ([]Project, error) {
	rows, err := s.q.Query(ctx, projectSelect+`
		where ($1::boolean or exists (
		        select 1 from project_members m
		        where m.project_id = p.id and m.member_id = nullif($2::text, '')::uuid))
		  and ($3::text = '' or p.status = $3::text)
		order by p.key`, all, memberID, status)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("read project: %w", err)
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

// ProjectRoles returns the roles (mentor, developer) a member holds on a project.
func (s *Store) ProjectRoles(ctx context.Context, projectID, memberID string) ([]string, error) {
	rows, err := s.q.Query(ctx, `
		select role from project_members
		where project_id = $1::uuid and member_id = $2::uuid
		order by role`, projectID, memberID)
	if err != nil {
		return nil, fmt.Errorf("read project roles: %w", err)
	}
	defer rows.Close()

	var roles []string
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return nil, fmt.Errorf("read project role: %w", err)
		}
		roles = append(roles, role)
	}
	return roles, rows.Err()
}

// AddProjectMember gives a member a role on a project. Adding a role they already hold does nothing.
func (s *Store) AddProjectMember(ctx context.Context, projectID, memberID, role string) error {
	_, err := s.q.Exec(ctx, `
		insert into project_members (project_id, member_id, role)
		values ($1::uuid, $2::uuid, $3)
		on conflict do nothing`, projectID, memberID, role)
	if err != nil {
		return fmt.Errorf("add %s %s to project %s: %w", role, memberID, projectID, err)
	}
	return nil
}
