package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Label is a per-project tag. Color is empty when none is set.
type Label struct {
	ID, ProjectID, Name, Color string
}

const labelSelect = `select id::text, project_id::text, name, coalesce(color, '') from labels`

func scanLabel(r scanner) (Label, error) {
	var l Label
	err := r.Scan(&l.ID, &l.ProjectID, &l.Name, &l.Color)
	return l, err
}

func (s *Store) InsertLabel(ctx context.Context, l Label) (Label, error) {
	_, err := s.q.Exec(ctx, `
		insert into labels (id, project_id, name, color)
		values ($1::uuid, $2::uuid, $3, nullif($4::text, ''))`, l.ID, l.ProjectID, l.Name, l.Color)
	if isUniqueViolation(err, "labels") {
		return Label{}, ErrNameTaken
	}
	if err != nil {
		return Label{}, fmt.Errorf("create label %q: %w", l.Name, err)
	}
	return l, nil
}

func (s *Store) FindLabel(ctx context.Context, id string) (Label, error) {
	l, err := scanLabel(s.q.QueryRow(ctx, labelSelect+` where id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Label{}, ErrNotFound
	}
	if err != nil {
		return Label{}, fmt.Errorf("find label %s: %w", id, err)
	}
	return l, nil
}

// ListLabels returns a project's labels by name.
func (s *Store) ListLabels(ctx context.Context, projectID string) ([]Label, error) {
	rows, err := s.q.Query(ctx, labelSelect+` where project_id = $1::uuid order by lower(name), id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list labels: %w", err)
	}
	defer rows.Close()

	var list []Label
	for rows.Next() {
		l, err := scanLabel(rows)
		if err != nil {
			return nil, fmt.Errorf("read label: %w", err)
		}
		list = append(list, l)
	}
	return list, rows.Err()
}

// UpdateLabel changes the name and/or the color. A nil field is left as it is; a pointer to
// an empty color clears it.
func (s *Store) UpdateLabel(ctx context.Context, id string, name, color *string) (Label, error) {
	l, err := scanLabel(s.q.QueryRow(ctx, `
		update labels set
			name  = coalesce($2::text, name),
			color = case when $3::text is null then color else nullif($3::text, '') end
		where id = $1::uuid
		returning id::text, project_id::text, name, coalesce(color, '')`, id, name, color))
	if errors.Is(err, pgx.ErrNoRows) {
		return Label{}, ErrNotFound
	}
	if isUniqueViolation(err, "labels") {
		return Label{}, ErrNameTaken
	}
	if err != nil {
		return Label{}, fmt.Errorf("update label %s: %w", id, err)
	}
	return l, nil
}

// DeleteLabel removes a label and detaches it from every task. Run it in a transaction.
func (s *Store) DeleteLabel(ctx context.Context, id string) error {
	if _, err := s.q.Exec(ctx, `delete from task_labels where label_id = $1::uuid`, id); err != nil {
		return fmt.Errorf("detach label %s from tasks: %w", id, err)
	}
	tag, err := s.q.Exec(ctx, `delete from labels where id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete label %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// LabelsInProject counts how many of the given label ids belong to the project.
func (s *Store) LabelsInProject(ctx context.Context, projectID string, ids []string) (int, error) {
	var n int
	err := s.q.QueryRow(ctx, `
		select count(*)::int from labels where project_id = $1::uuid and id = any($2::uuid[])`,
		projectID, ids).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("check labels of project %s: %w", projectID, err)
	}
	return n, nil
}
