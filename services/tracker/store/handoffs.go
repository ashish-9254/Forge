package store

import (
	"context"
	"fmt"
	"time"
)

// Handoff is one assignment of a task. Rows are only ever added, never edited.
type Handoff struct {
	ID, TaskID, FromID, ToID, Note string // Note is "" when none was given
	CreatedAt                      time.Time
}

// InsertHandoff saves a handoff and returns it with its time. Run it in the same transaction
// as the assignee change it records.
func (s *Store) InsertHandoff(ctx context.Context, h Handoff) (Handoff, error) {
	err := s.q.QueryRow(ctx, `
		insert into handoffs (id, task_id, from_id, to_id, note, created_at)
		values ($1::uuid, $2::uuid, $3::uuid, $4::uuid, nullif($5::text, ''), clock_timestamp())
		returning created_at`,
		h.ID, h.TaskID, h.FromID, h.ToID, h.Note).Scan(&h.CreatedAt)
	if err != nil {
		return Handoff{}, fmt.Errorf("save the handoff of task %s: %w", h.TaskID, err)
	}
	return h, nil
}

// SetTaskAssignee makes a member the task's assignee, and moves the task to the given state
// when one is given (nil leaves the state alone). Only a handoff may call it.
func (s *Store) SetTaskAssignee(ctx context.Context, taskID, assigneeID string, state *string) (Task, error) {
	tag, err := s.q.Exec(ctx, `
		update tasks set assignee_id = $2::uuid, state = coalesce($3::text, state), updated_at = now()
		where id = $1::uuid`, taskID, assigneeID, state)
	if err != nil {
		return Task{}, fmt.Errorf("assign task %s: %w", taskID, err)
	}
	if tag.RowsAffected() == 0 {
		return Task{}, ErrNotFound
	}
	return s.FindTaskByID(ctx, taskID)
}
