package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// TaskUpdate lists the fields to change. A nil field is left as it is. For description,
// acceptance criteria, previous state, reviewer, milestone and due date an empty string clears
// the field; for the estimate, 0 does.
type TaskUpdate struct {
	Title, Description, AcceptanceCriteria, State, PreviousState, Priority, Type *string
	ReviewerID, MilestoneID, DueDate                                             *string
	Estimate                                                                     *int32
}

// UpdateTask changes the given fields of a task and returns the task as it is now.
func (s *Store) UpdateTask(ctx context.Context, id string, u TaskUpdate) (Task, error) {
	tag, err := s.q.Exec(ctx, `
		update tasks set
			title               = coalesce($2::text, title),
			description         = case when $3::text is null then description else nullif($3::text, '') end,
			acceptance_criteria = case when $4::text is null then acceptance_criteria else nullif($4::text, '') end,
			state               = coalesce($5::text, state),
			previous_state      = case when $6::text is null then previous_state else nullif($6::text, '') end,
			priority            = coalesce($7::text, priority),
			type                = coalesce($8::text, type),
			reviewer_id         = case when $9::text is null then reviewer_id else nullif($9::text, '')::uuid end,
			milestone_id        = case when $10::text is null then milestone_id else nullif($10::text, '')::uuid end,
			due_date            = case when $11::text is null then due_date else nullif($11::text, '')::date end,
			estimate            = case when $12::int is null then estimate else nullif($12::int, 0) end,
			updated_at          = now()
		where id = $1::uuid`,
		id, u.Title, u.Description, u.AcceptanceCriteria, u.State, u.PreviousState, u.Priority, u.Type,
		u.ReviewerID, u.MilestoneID, u.DueDate, u.Estimate)
	if err != nil {
		return Task{}, fmt.Errorf("update task %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return Task{}, ErrNotFound
	}
	return s.FindTaskByID(ctx, id)
}

// TaskPreviousState returns the state a Blocked task goes back to ("" when none is remembered).
func (s *Store) TaskPreviousState(ctx context.Context, id string) (string, error) {
	var previous string
	err := s.q.QueryRow(ctx, `select coalesce(previous_state, '') from tasks where id = $1::uuid`, id).Scan(&previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read the previous state of task %s: %w", id, err)
	}
	return previous, nil
}

// ReplaceTaskLabels makes the given labels the task's whole label set. Run it in a transaction.
func (s *Store) ReplaceTaskLabels(ctx context.Context, taskID string, labelIDs []string) error {
	if _, err := s.q.Exec(ctx, `delete from task_labels where task_id = $1::uuid`, taskID); err != nil {
		return fmt.Errorf("clear labels of task %s: %w", taskID, err)
	}
	return s.AddTaskLabels(ctx, taskID, labelIDs)
}

// TaskSearch says what to look for. Every word must match the title, the description or the key.
type TaskSearch struct {
	ProjectID string // empty means every project the member may see
	MemberID  string // whose projects count when All is false
	All       bool   // true for admins: every project
	Words     []string
	Exact     string // the whole query; a task whose key equals it comes first
	Limit     int
}

// SearchTasks returns matching tasks: an exact key match first, then the most recently updated.
func (s *Store) SearchTasks(ctx context.Context, q TaskSearch) ([]Task, error) {
	words := make([]string, len(q.Words))
	for i, w := range q.Words {
		words[i] = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w) // match them literally
	}
	rows, err := s.q.Query(ctx, taskSelect+`
		where ($1::text = '' or t.project_id = nullif($1::text, '')::uuid)
		  and ($2::boolean or exists (
		          select 1 from project_members m
		          where m.project_id = t.project_id and m.member_id = nullif($3::text, '')::uuid))
		  and not exists (
		          select 1 from unnest($4::text[]) w
		          where not (t.title ilike '%' || w || '%'
		                  or coalesce(t.description, '') ilike '%' || w || '%'
		                  or (p.key || '-' || t.number::text) ilike '%' || w || '%'))
		order by (upper(p.key || '-' || t.number::text) = upper($5::text)) desc, t.updated_at desc, t.id desc
		limit $6`, q.ProjectID, q.All, q.MemberID, words, q.Exact, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("search tasks: %w", err)
	}
	defer rows.Close()

	var list []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("read task: %w", err)
		}
		list = append(list, t)
	}
	return list, rows.Err()
}
