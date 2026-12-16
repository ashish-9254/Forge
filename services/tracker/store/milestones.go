package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNameTaken means a milestone or label with that name (in any letter case) already exists in the project.
var ErrNameTaken = errors.New("that name is already used in this project")

// isUniqueViolation reports whether err is a unique-constraint failure on the given table.
func isUniqueViolation(err error, table string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.TableName == table
}

// Milestone groups tasks under a due date. Cancelled tasks are left out of TotalTasks.
type Milestone struct {
	ID, ProjectID, Name   string
	DueDate               string // YYYY-MM-DD, empty when there is none
	TotalTasks, DoneTasks int
}

const milestoneSelect = `
	select m.id::text, m.project_id::text, m.name, coalesce(m.due_date::text, ''),
	       (select count(*) from tasks t where t.milestone_id = m.id and t.state <> 'cancelled')::int,
	       (select count(*) from tasks t where t.milestone_id = m.id and t.state = 'done')::int
	from milestones m`

func scanMilestone(r scanner) (Milestone, error) {
	var m Milestone
	err := r.Scan(&m.ID, &m.ProjectID, &m.Name, &m.DueDate, &m.TotalTasks, &m.DoneTasks)
	return m, err
}

func (s *Store) InsertMilestone(ctx context.Context, m Milestone) (Milestone, error) {
	_, err := s.q.Exec(ctx, `
		insert into milestones (id, project_id, name, due_date)
		values ($1::uuid, $2::uuid, $3, nullif($4::text, '')::date)`,
		m.ID, m.ProjectID, m.Name, m.DueDate)
	if isUniqueViolation(err, "milestones") {
		return Milestone{}, ErrNameTaken
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("create milestone %q: %w", m.Name, err)
	}
	return s.FindMilestone(ctx, m.ID)
}

func (s *Store) FindMilestone(ctx context.Context, id string) (Milestone, error) {
	m, err := scanMilestone(s.q.QueryRow(ctx, milestoneSelect+` where m.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Milestone{}, ErrNotFound
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("find milestone %s: %w", id, err)
	}
	return m, nil
}

// ListMilestones returns a project's milestones: dated ones first by date, then undated ones by name.
func (s *Store) ListMilestones(ctx context.Context, projectID string) ([]Milestone, error) {
	rows, err := s.q.Query(ctx, milestoneSelect+`
		where m.project_id = $1::uuid
		order by m.due_date nulls last, lower(m.name), m.id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list milestones: %w", err)
	}
	defer rows.Close()

	var list []Milestone
	for rows.Next() {
		m, err := scanMilestone(rows)
		if err != nil {
			return nil, fmt.Errorf("read milestone: %w", err)
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// UpdateMilestone changes the name and/or the due date. A nil field is left as it is; a
// pointer to an empty date clears it.
func (s *Store) UpdateMilestone(ctx context.Context, id string, name, dueDate *string) (Milestone, error) {
	tag, err := s.q.Exec(ctx, `
		update milestones set
			name     = coalesce($2::text, name),
			due_date = case when $3::text is null then due_date else nullif($3::text, '')::date end
		where id = $1::uuid`, id, name, dueDate)
	if isUniqueViolation(err, "milestones") {
		return Milestone{}, ErrNameTaken
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("update milestone %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return Milestone{}, ErrNotFound
	}
	return s.FindMilestone(ctx, id)
}
