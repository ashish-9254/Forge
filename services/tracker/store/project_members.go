package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ProjectMember is one role a member holds on a project. A person with two roles has two rows.
type ProjectMember struct {
	MemberID   string
	Role       string // mentor or developer
	AddedAt    time.Time
	FlagReason string // set when the person's platform roles no longer allow this role
}

// LockProject locks the project row until the transaction ends, so changes to its members
// happen one at a time. Call it first in any transaction that checks and then changes members.
func (s *Store) LockProject(ctx context.Context, projectID string) error {
	var one int
	err := s.q.QueryRow(ctx, `select 1 from projects where id = $1::uuid for update`, projectID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock project %s: %w", projectID, err)
	}
	return nil
}

// ProjectMembers returns every role row of a project, mentors first.
func (s *Store) ProjectMembers(ctx context.Context, projectID string) ([]ProjectMember, error) {
	rows, err := s.q.Query(ctx, `
		select member_id::text, role, added_at, coalesce(flag_reason, '')
		from project_members
		where project_id = $1::uuid
		order by case role when 'mentor' then 0 else 1 end, added_at, member_id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list members of project %s: %w", projectID, err)
	}
	defer rows.Close()

	var members []ProjectMember
	for rows.Next() {
		var m ProjectMember
		if err := rows.Scan(&m.MemberID, &m.Role, &m.AddedAt, &m.FlagReason); err != nil {
			return nil, fmt.Errorf("read project member: %w", err)
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// RemoveProjectRoles deletes the given roles of a member on a project. Their history
// (comments, handoffs, timeline entries) is not touched.
func (s *Store) RemoveProjectRoles(ctx context.Context, projectID, memberID string, roles []string) error {
	_, err := s.q.Exec(ctx, `
		delete from project_members
		where project_id = $1::uuid and member_id = $2::uuid and role = any($3::text[])`,
		projectID, memberID, roles)
	if err != nil {
		return fmt.Errorf("remove %v of %s from project %s: %w", roles, memberID, projectID, err)
	}
	return nil
}
