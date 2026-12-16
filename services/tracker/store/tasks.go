package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Task is a row of the tasks table with its project's key. Optional fields are empty (or
// zero) when not set.
type Task struct {
	ID, ProjectID, ProjectKey, ProjectStatus string
	Number                                   int
	Title, Description, AcceptanceCriteria   string
	State, Priority, Type                    string
	AssigneeID, ReviewerID, CreatorID        string
	MilestoneID                              string
	DueDate                                  string // YYYY-MM-DD
	Estimate                                 int    // points; 0 means none
	HasOpenBlockers                          bool   // some blocker is neither done nor cancelled
	CreatedAt, UpdatedAt                     time.Time
}

func (t Task) Key() string { return fmt.Sprintf("%s-%d", t.ProjectKey, t.Number) }

const taskSelect = `
	select t.id::text, t.project_id::text, p.key, p.status, t.number, t.title,
	       coalesce(t.description, ''), coalesce(t.acceptance_criteria, ''),
	       t.state, t.priority, t.type,
	       coalesce(t.assignee_id::text, ''), coalesce(t.reviewer_id::text, ''), t.creator_id::text,
	       coalesce(t.milestone_id::text, ''), coalesce(t.due_date::text, ''), coalesce(t.estimate, 0),
	       exists (select 1 from task_dependencies d join tasks b on b.id = d.blocker_id
	               where d.blocked_id = t.id and b.state not in ('done', 'cancelled')),
	       t.created_at, t.updated_at
	from tasks t join projects p on p.id = t.project_id`

func scanTask(r scanner) (Task, error) {
	var t Task
	err := r.Scan(&t.ID, &t.ProjectID, &t.ProjectKey, &t.ProjectStatus, &t.Number, &t.Title,
		&t.Description, &t.AcceptanceCriteria, &t.State, &t.Priority, &t.Type,
		&t.AssigneeID, &t.ReviewerID, &t.CreatorID, &t.MilestoneID, &t.DueDate, &t.Estimate,
		&t.HasOpenBlockers, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) FindTaskByID(ctx context.Context, id string) (Task, error) {
	return s.findTask(ctx, taskSelect+` where t.id = $1::uuid`, id)
}

// FindTaskByKey finds a task by its project key and number (CHK and 142).
func (s *Store) FindTaskByKey(ctx context.Context, projectKey string, number int) (Task, error) {
	return s.findTask(ctx, taskSelect+` where p.key = $1 and t.number = $2`, projectKey, number)
}

func (s *Store) findTask(ctx context.Context, query string, args ...any) (Task, error) {
	t, err := scanTask(s.q.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("find task: %w", err)
	}
	return t, nil
}

// NewTask is what InsertTask saves. There is no assignee and no state: a new task is in Backlog.
type NewTask struct {
	ID, ProjectID, Title, Description, AcceptanceCriteria, Priority, Type string
	ReviewerID, CreatorID, MilestoneID, DueDate                           string
	Estimate                                                              int
}

// InsertTask numbers and saves a new Backlog task. Run it in a transaction: the number is
// claimed by raising the project's counter, which locks the project row, so two tasks created
// at once never get the same number.
func (s *Store) InsertTask(ctx context.Context, n NewTask) (Task, error) {
	var number int
	err := s.q.QueryRow(ctx, `
		update projects set next_task_number = next_task_number + 1
		where id = $1::uuid
		returning next_task_number - 1`, n.ProjectID).Scan(&number)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("claim a task number in project %s: %w", n.ProjectID, err)
	}
	_, err = s.q.Exec(ctx, `
		insert into tasks (id, project_id, number, title, description, acceptance_criteria, priority, type,
		                   reviewer_id, creator_id, milestone_id, due_date, estimate)
		values ($1::uuid, $2::uuid, $3::int, $4, nullif($5::text, ''), nullif($6::text, ''), $7, $8,
		        nullif($9::text, '')::uuid, $10::uuid, nullif($11::text, '')::uuid, nullif($12::text, '')::date,
		        nullif($13::int, 0))`,
		n.ID, n.ProjectID, number, n.Title, n.Description, n.AcceptanceCriteria, n.Priority, n.Type,
		n.ReviewerID, n.CreatorID, n.MilestoneID, n.DueDate, n.Estimate)
	if err != nil {
		return Task{}, fmt.Errorf("create task %q: %w", n.Title, err)
	}
	return s.FindTaskByID(ctx, n.ID)
}

// AddTaskLabels attaches labels to a task. Labels it already has are left alone.
func (s *Store) AddTaskLabels(ctx context.Context, taskID string, labelIDs []string) error {
	if len(labelIDs) == 0 {
		return nil
	}
	_, err := s.q.Exec(ctx, `
		insert into task_labels (task_id, label_id)
		select $1::uuid, unnest($2::uuid[])
		on conflict do nothing`, taskID, labelIDs)
	if err != nil {
		return fmt.Errorf("attach labels to task %s: %w", taskID, err)
	}
	return nil
}

// TaskLabels returns the labels of the given tasks, keyed by task id, each list by name.
// Tasks without labels are missing from the result.
func (s *Store) TaskLabels(ctx context.Context, taskIDs []string) (map[string][]Label, error) {
	byTask := make(map[string][]Label, len(taskIDs))
	if len(taskIDs) == 0 {
		return byTask, nil
	}
	rows, err := s.q.Query(ctx, `
		select tl.task_id::text, l.id::text, l.project_id::text, l.name, coalesce(l.color, '')
		from task_labels tl join labels l on l.id = tl.label_id
		where tl.task_id = any($1::uuid[])
		order by lower(l.name), l.id`, taskIDs)
	if err != nil {
		return nil, fmt.Errorf("read task labels: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var taskID string
		var l Label
		if err := rows.Scan(&taskID, &l.ID, &l.ProjectID, &l.Name, &l.Color); err != nil {
			return nil, fmt.Errorf("read task label: %w", err)
		}
		byTask[taskID] = append(byTask[taskID], l)
	}
	return byTask, rows.Err()
}

// Subtask is one line of a task's checklist.
type Subtask struct {
	ID, Text string
	Done     bool
	Position int
}

func (s *Store) Subtasks(ctx context.Context, taskID string) ([]Subtask, error) {
	rows, err := s.q.Query(ctx, `
		select id::text, text, done, position from subtasks
		where task_id = $1::uuid order by position, id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("read subtasks: %w", err)
	}
	defer rows.Close()

	var list []Subtask
	for rows.Next() {
		var st Subtask
		if err := rows.Scan(&st.ID, &st.Text, &st.Done, &st.Position); err != nil {
			return nil, fmt.Errorf("read subtask: %w", err)
		}
		list = append(list, st)
	}
	return list, rows.Err()
}

// TaskLink is a short pointer to another task.
type TaskLink struct {
	ID, Key, Title, State string
}

// Blocking returns the tasks that wait for this one.
func (s *Store) Blocking(ctx context.Context, taskID string) ([]TaskLink, error) {
	return s.links(ctx, taskID, "blocker_id", "blocked_id")
}

// BlockedBy returns the tasks this one waits for.
func (s *Store) BlockedBy(ctx context.Context, taskID string) ([]TaskLink, error) {
	return s.links(ctx, taskID, "blocked_id", "blocker_id")
}

// links follows task_dependencies from one column to the other (only fixed column names are passed in).
func (s *Store) links(ctx context.Context, taskID, from, to string) ([]TaskLink, error) {
	rows, err := s.q.Query(ctx, `
		select o.id::text, p.key || '-' || o.number::text, o.title, o.state
		from task_dependencies d
		join tasks o on o.id = d.`+to+`
		join projects p on p.id = o.project_id
		where d.`+from+` = $1::uuid
		order by p.key, o.number`, taskID)
	if err != nil {
		return nil, fmt.Errorf("read task dependencies: %w", err)
	}
	defer rows.Close()

	var list []TaskLink
	for rows.Next() {
		var l TaskLink
		if err := rows.Scan(&l.ID, &l.Key, &l.Title, &l.State); err != nil {
			return nil, fmt.Errorf("read task dependency: %w", err)
		}
		list = append(list, l)
	}
	return list, rows.Err()
}

// TaskCursor marks where the previous page of a task list ended.
type TaskCursor struct {
	UpdatedAt time.Time
	ID        string
}

// TaskFilter says which tasks to list. Empty fields do not filter.
type TaskFilter struct {
	ProjectID     string // empty means every project the member may see
	MemberID      string // whose projects count when All is false
	All           bool   // true for admins: every project
	States        []string
	Priorities    []string
	AssigneeID    string
	MilestoneID   string
	ReviewerID    string
	LabelIDs      []string // tasks that have any of these labels
	DueBefore     string   // YYYY-MM-DD; tasks due strictly before this date
	UpdatedBefore *time.Time
	After         *TaskCursor // continue after this task
	Limit         int
}

const taskListQuery = `
	where ($1::text = '' or t.project_id = nullif($1::text, '')::uuid)
	  and ($2::boolean or exists (
	          select 1 from project_members m
	          where m.project_id = t.project_id and m.member_id = nullif($3::text, '')::uuid))
	  and (coalesce(cardinality($4::text[]), 0) = 0 or t.state = any($4::text[]))
	  and (coalesce(cardinality($5::text[]), 0) = 0 or t.priority = any($5::text[]))
	  and ($6::text = '' or t.assignee_id = nullif($6::text, '')::uuid)
	  and ($7::text = '' or t.milestone_id = nullif($7::text, '')::uuid)
	  and ($8::text = '' or t.reviewer_id = nullif($8::text, '')::uuid)
	  and (coalesce(cardinality($9::uuid[]), 0) = 0 or exists (
	          select 1 from task_labels tl where tl.task_id = t.id and tl.label_id = any($9::uuid[])))
	  and ($10::text = '' or t.due_date < nullif($10::text, '')::date)
	  and ($11::timestamptz is null or t.updated_at < $11::timestamptz)
	  and ($12::timestamptz is null or (t.updated_at, t.id) < ($12::timestamptz, nullif($13::text, '')::uuid))
	order by t.updated_at desc, t.id desc
	limit $14`

// ListTasks returns tasks newest-updated first, ties broken by id, so a page can continue
// exactly where the previous one ended.
func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	var cursorAt *time.Time
	cursorID := ""
	if f.After != nil {
		at := f.After.UpdatedAt
		cursorAt, cursorID = &at, f.After.ID
	}
	rows, err := s.q.Query(ctx, taskSelect+taskListQuery,
		f.ProjectID, f.All, f.MemberID, f.States, f.Priorities, f.AssigneeID, f.MilestoneID, f.ReviewerID,
		f.LabelIDs, f.DueBefore, f.UpdatedBefore, cursorAt, cursorID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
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
