package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Store) CountSubtasks(ctx context.Context, taskID string) (int, error) {
	var n int
	err := s.q.QueryRow(ctx, `select count(*)::int from subtasks where task_id = $1::uuid`, taskID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count checklist items: %w", err)
	}
	return n, nil
}

// AddSubtask appends an item at the end of a task's checklist.
func (s *Store) AddSubtask(ctx context.Context, taskID, text string) (Subtask, error) {
	var st Subtask
	err := s.q.QueryRow(ctx, `
		insert into subtasks (id, task_id, text, position)
		values ($1::uuid, $2::uuid, $3,
		        coalesce((select max(position) from subtasks where task_id = $2::uuid), 0) + 1)
		returning id::text, text, done, position`, uuid.NewString(), taskID, text).
		Scan(&st.ID, &st.Text, &st.Done, &st.Position)
	if err != nil {
		return Subtask{}, fmt.Errorf("add checklist item to task %s: %w", taskID, err)
	}
	return st, nil
}

// FindSubtask returns an item and the id of the task it belongs to.
func (s *Store) FindSubtask(ctx context.Context, id string) (Subtask, string, error) {
	var st Subtask
	var taskID string
	err := s.q.QueryRow(ctx, `
		select id::text, text, done, position, task_id::text from subtasks where id = $1::uuid`, id).
		Scan(&st.ID, &st.Text, &st.Done, &st.Position, &taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subtask{}, "", ErrNotFound
	}
	if err != nil {
		return Subtask{}, "", fmt.Errorf("find checklist item %s: %w", id, err)
	}
	return st, taskID, nil
}

// UpdateSubtask changes the text and/or the done flag. A nil field is left as it is.
func (s *Store) UpdateSubtask(ctx context.Context, id string, text *string, done *bool) (Subtask, error) {
	var st Subtask
	err := s.q.QueryRow(ctx, `
		update subtasks set text = coalesce($2::text, text), done = coalesce($3::boolean, done)
		where id = $1::uuid
		returning id::text, text, done, position`, id, text, done).
		Scan(&st.ID, &st.Text, &st.Done, &st.Position)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subtask{}, ErrNotFound
	}
	if err != nil {
		return Subtask{}, fmt.Errorf("update checklist item %s: %w", id, err)
	}
	return st, nil
}

func (s *Store) DeleteSubtask(ctx context.Context, id string) error {
	tag, err := s.q.Exec(ctx, `delete from subtasks where id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete checklist item %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSubtaskOrder numbers a task's items 1, 2, 3... in the order given.
func (s *Store) SetSubtaskOrder(ctx context.Context, taskID string, ids []string) error {
	_, err := s.q.Exec(ctx, `
		update subtasks s set position = v.pos
		from (select id, ord::int as pos from unnest($2::uuid[]) with ordinality as u(id, ord)) v
		where s.id = v.id and s.task_id = $1::uuid`, taskID, ids)
	if err != nil {
		return fmt.Errorf("order the checklist of task %s: %w", taskID, err)
	}
	return nil
}

// CloseSubtaskGaps renumbers a task's items 1, 2, 3... in their current order, so deleting an
// item leaves no gap. Run it in the same transaction as the delete.
func (s *Store) CloseSubtaskGaps(ctx context.Context, taskID string) error {
	_, err := s.q.Exec(ctx, `
		update subtasks s set position = r.pos
		from (select id, row_number() over (order by position, id)::int as pos
		      from subtasks where task_id = $1::uuid) r
		where s.id = r.id and s.position <> r.pos`, taskID)
	if err != nil {
		return fmt.Errorf("close the gaps in the checklist of task %s: %w", taskID, err)
	}
	return nil
}
