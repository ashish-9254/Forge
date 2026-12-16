package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
)

func mustTask(t *testing.T, s *Store, projectID, title string) Task {
	t.Helper()
	task, err := s.InsertTask(context.Background(), NewTask{
		ID: uuid.NewString(), ProjectID: projectID, Title: title, Priority: "medium", Type: "feature",
		CreatorID: uuid.NewString(),
	})
	if err != nil {
		t.Fatalf("insert task %q: %v", title, err)
	}
	return task
}

func mustExec(t *testing.T, s *Store, sql string, args ...any) {
	t.Helper()
	if _, err := s.q.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func titlesOf(tasks []Task) []string {
	var titles []string
	for _, task := range tasks {
		titles = append(titles, task.Title)
	}
	return titles
}

func TestTaskNumbersCountUpPerProjectAndKeysResolve(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))

	first := mustTask(t, s, p.ID, "First")
	second := mustTask(t, s, p.ID, "Second")
	other := mustTask(t, s, q.ID, "Other project")

	if first.Number != 1 || second.Number != 2 || other.Number != 1 {
		t.Fatalf("numbers should count up per project, got %d, %d and %d", first.Number, second.Number, other.Number)
	}
	if second.Key() != p.Key+"-2" {
		t.Fatalf("expected key %s-2, got %s", p.Key, second.Key())
	}
	byKey, err := s.FindTaskByKey(ctx, p.Key, 2)
	if err != nil || byKey.ID != second.ID {
		t.Fatalf("expected the second task by key, got %+v, %v", byKey, err)
	}
	byID, err := s.FindTaskByID(ctx, first.ID)
	if err != nil || byID.Title != "First" || byID.State != "backlog" || byID.Priority != "medium" ||
		byID.Type != "feature" || byID.ProjectKey != p.Key || byID.ProjectStatus != "active" ||
		byID.Description != "" || byID.AssigneeID != "" || byID.ReviewerID != "" || byID.MilestoneID != "" ||
		byID.DueDate != "" || byID.Estimate != 0 || byID.HasOpenBlockers || byID.CreatedAt.IsZero() {
		t.Fatalf("unexpected task %+v, %v", byID, err)
	}
	if _, err := s.FindTaskByKey(ctx, p.Key, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for an unknown number, got %v", err)
	}
	if _, err := s.FindTaskByID(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for an unknown id, got %v", err)
	}
}

func TestTaskFieldsRoundTrip(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))
	m := mustMilestone(t, s, p.ID, "Beta", "")
	reviewer, creator := uuid.NewString(), uuid.NewString()

	task, err := s.InsertTask(context.Background(), NewTask{
		ID: uuid.NewString(), ProjectID: p.ID, Title: "Full", Description: "Why", AcceptanceCriteria: "1. Works",
		Priority: "urgent", Type: "bug", ReviewerID: reviewer, CreatorID: creator, MilestoneID: m.ID,
		DueDate: "2027-03-14", Estimate: 5,
	})

	if err != nil {
		t.Fatal(err)
	}
	if task.Description != "Why" || task.AcceptanceCriteria != "1. Works" || task.Priority != "urgent" ||
		task.Type != "bug" || task.ReviewerID != reviewer || task.CreatorID != creator ||
		task.MilestoneID != m.ID || task.DueDate != "2027-03-14" || task.Estimate != 5 || task.State != "backlog" {
		t.Fatalf("unexpected task %+v", task)
	}
}

func TestOpenBlockersAndDependencyLinks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	a, b := mustTask(t, s, p.ID, "Blocker"), mustTask(t, s, p.ID, "Waiting")
	mustExec(t, s, `insert into task_dependencies (blocker_id, blocked_id) values ($1::uuid, $2::uuid)`, a.ID, b.ID)
	flag := func(id string) bool {
		t.Helper()
		task, err := s.FindTaskByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return task.HasOpenBlockers
	}

	if !flag(b.ID) || flag(a.ID) {
		t.Fatal("the waiting task should have an open blocker, the blocker should not")
	}
	blocking, err := s.Blocking(ctx, a.ID)
	if err != nil || len(blocking) != 1 || blocking[0] != (TaskLink{ID: b.ID, Key: b.Key(), Title: "Waiting", State: "backlog"}) {
		t.Fatalf("unexpected blocking list %+v, %v", blocking, err)
	}
	blockedBy, err := s.BlockedBy(ctx, b.ID)
	if err != nil || len(blockedBy) != 1 || blockedBy[0] != (TaskLink{ID: a.ID, Key: a.Key(), Title: "Blocker", State: "backlog"}) {
		t.Fatalf("unexpected blocked-by list %+v, %v", blockedBy, err)
	}

	mustExec(t, s, `update tasks set state = 'in_progress' where id = $1::uuid`, a.ID)
	if !flag(b.ID) {
		t.Fatal("a blocker in progress is still open")
	}
	for _, state := range []string{"done", "cancelled"} {
		mustExec(t, s, `update tasks set state = $2 where id = $1::uuid`, a.ID, state)
		if flag(b.ID) {
			t.Fatalf("a %s blocker is no longer open", state)
		}
	}
}

func TestSubtasksAreListedInOrder(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "With a checklist")
	mustExec(t, s, `insert into subtasks (id, task_id, text, done, position) values ($1::uuid, $2::uuid, 'second', true, 2)`, uuid.NewString(), task.ID)
	mustExec(t, s, `insert into subtasks (id, task_id, text, done, position) values ($1::uuid, $2::uuid, 'first', false, 1)`, uuid.NewString(), task.ID)

	list, err := s.Subtasks(context.Background(), task.ID)

	if err != nil || len(list) != 2 || list[0].Text != "first" || list[0].Done || list[1].Text != "second" || !list[1].Done || list[1].Position != 2 {
		t.Fatalf("expected the checklist in order, got %+v, %v", list, err)
	}
}

func TestTaskLabelsForSeveralTasks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	upper, lower := mustLabel(t, s, p.ID, "Alpha", ""), mustLabel(t, s, p.ID, "beta", "#112233")
	one, two, bare := mustTask(t, s, p.ID, "one"), mustTask(t, s, p.ID, "two"), mustTask(t, s, p.ID, "bare")
	for _, add := range []struct {
		task   Task
		labels []string
	}{{one, []string{lower.ID, upper.ID}}, {two, []string{lower.ID}}} {
		if err := s.AddTaskLabels(ctx, add.task.ID, add.labels); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddTaskLabels(ctx, one.ID, []string{upper.ID}); err != nil {
		t.Fatalf("adding a label the task already has should do nothing: %v", err)
	}

	got, err := s.TaskLabels(ctx, []string{one.ID, two.ID, bare.ID})

	if err != nil {
		t.Fatal(err)
	}
	if len(got[one.ID]) != 2 || got[one.ID][0].Name != "Alpha" || got[one.ID][1].Name != "beta" || got[one.ID][1].Color != "#112233" {
		t.Fatalf("expected Alpha then beta for the first task, got %+v", got[one.ID])
	}
	if len(got[two.ID]) != 1 || got[two.ID][0].Name != "beta" {
		t.Fatalf("unexpected labels for the second task %+v", got[two.ID])
	}
	if _, found := got[bare.ID]; found {
		t.Fatal("a task without labels should be missing from the result")
	}
}

func TestListTasksFilters(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	assignee, reviewer := uuid.NewString(), uuid.NewString()
	m := mustMilestone(t, s, p.ID, "Beta", "")
	label := mustLabel(t, s, p.ID, "frontend", "")

	one := mustTask(t, s, p.ID, "one")
	two := mustTask(t, s, p.ID, "two")
	three := mustTask(t, s, p.ID, "three")
	four := mustTask(t, s, p.ID, "four")
	mustExec(t, s, `update tasks set state = 'in_progress', priority = 'high', assignee_id = $2::uuid, milestone_id = $3::uuid where id = $1::uuid`, two.ID, assignee, m.ID)
	mustExec(t, s, `update tasks set state = 'done', priority = 'low', due_date = '2027-01-10', reviewer_id = $2::uuid where id = $1::uuid`, three.ID, reviewer)
	mustExec(t, s, `update tasks set priority = 'urgent', updated_at = '2020-01-01T00:00:00Z' where id = $1::uuid`, four.ID)
	for _, id := range []string{one.ID, three.ID} {
		if err := s.AddTaskLabels(ctx, id, []string{label.ID}); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name   string
		filter TaskFilter
		want   []string
	}{
		{"no filter", TaskFilter{}, []string{"four", "one", "three", "two"}},
		{"by state", TaskFilter{States: []string{"in_progress", "done"}}, []string{"three", "two"}},
		{"by priority", TaskFilter{Priorities: []string{"urgent"}}, []string{"four"}},
		{"by assignee", TaskFilter{AssigneeID: assignee}, []string{"two"}},
		{"by milestone", TaskFilter{MilestoneID: m.ID}, []string{"two"}},
		{"by reviewer", TaskFilter{ReviewerID: reviewer}, []string{"three"}},
		{"by any of the labels", TaskFilter{LabelIDs: []string{label.ID}}, []string{"one", "three"}},
		{"due before a date", TaskFilter{DueBefore: "2027-02-01"}, []string{"three"}},
		{"updated before a time", TaskFilter{UpdatedBefore: &old}, []string{"four"}},
		{"state and label together", TaskFilter{States: []string{"done"}, LabelIDs: []string{label.ID}}, []string{"three"}},
		{"nothing matches", TaskFilter{States: []string{"blocked"}}, nil},
	}
	for _, c := range cases {
		f := c.filter
		f.ProjectID, f.All, f.Limit = p.ID, true, 100
		tasks, err := s.ListTasks(ctx, f)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := titlesOf(tasks)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: expected %v, got %v", c.name, c.want, got)
		}
	}
}

func TestListTasksPagesNewestFirstWithTiesBrokenById(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	base := time.Now().Truncate(time.Microsecond)
	type stamped struct {
		id string
		at time.Time
	}
	var all []stamped
	for i, hours := range []int{5, 4, 3, 2, 2} { // the last two share a time
		task := mustTask(t, s, p.ID, fmt.Sprintf("task %d", i+1))
		at := base.Add(-time.Duration(hours) * time.Hour)
		mustExec(t, s, `update tasks set updated_at = $2 where id = $1::uuid`, task.ID, at)
		all = append(all, stamped{task.ID, at})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].at.Equal(all[j].at) {
			return all[i].at.After(all[j].at)
		}
		return all[i].id > all[j].id
	})
	var want []string
	for _, a := range all {
		want = append(want, a.id)
	}

	var got []string
	var after *TaskCursor
	for {
		rows, err := s.ListTasks(ctx, TaskFilter{ProjectID: p.ID, All: true, Limit: 3, After: after})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			got = append(got, r.ID)
		}
		if len(rows) < 3 {
			break
		}
		last := rows[len(rows)-1]
		after = &TaskCursor{UpdatedAt: last.UpdatedAt, ID: last.ID}
	}

	if !slices.Equal(got, want) {
		t.Fatalf("expected the tasks newest first, with no repeats or gaps across pages:\nwant %v\n got %v", want, got)
	}
}

func TestListTasksOnlyReachesProjectsTheMemberBelongsTo(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))
	member := uuid.NewString()
	if err := s.AddProjectMember(ctx, p.ID, member, "developer"); err != nil {
		t.Fatal(err)
	}
	mine, theirs := mustTask(t, s, p.ID, "mine"), mustTask(t, s, q.ID, "theirs")
	ids := func(f TaskFilter) []string {
		t.Helper()
		f.Limit = 1000
		tasks, err := s.ListTasks(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, task := range tasks {
			out = append(out, task.ID)
		}
		return out
	}

	if got := ids(TaskFilter{MemberID: member}); !slices.Contains(got, mine.ID) || slices.Contains(got, theirs.ID) {
		t.Fatal("a member should reach only the tasks of their own projects")
	}
	if got := ids(TaskFilter{MemberID: member, ProjectID: q.ID}); len(got) != 0 {
		t.Fatalf("asking for a project the member is not in should give nothing, got %v", got)
	}
	if got := ids(TaskFilter{All: true}); !slices.Contains(got, mine.ID) || !slices.Contains(got, theirs.ID) {
		t.Fatal("an admin listing should reach every project")
	}
	if got := ids(TaskFilter{MemberID: uuid.NewString()}); slices.Contains(got, mine.ID) || slices.Contains(got, theirs.ID) {
		t.Fatal("someone in neither project should reach neither task")
	}
}

func TestTimelineEntriesAreStoredInOrder(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Watched")
	actor := uuid.NewString()

	if err := s.AddTimelineEntry(ctx, TimelineEntry{TaskID: task.ID, ActorID: actor, Type: "created"}); err != nil {
		t.Fatal(err)
	}
	err := s.AddTimelineEntry(ctx, TimelineEntry{
		TaskID: task.ID, Type: "ci_result", Data: map[string]any{"result": "passed"},
		LinkURL: "https://example.test/run/1", Visibility: "internal",
	})
	if err != nil {
		t.Fatal(err)
	}

	rows, err := s.q.Query(ctx, `
		select type, coalesce(actor_id::text, ''), data::text, coalesce(link_url, ''), visibility
		from timeline_events where task_id = $1::uuid order by created_at, id`, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][5]string
	for rows.Next() {
		var r [5]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3], &r[4]); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	want := [][5]string{
		{"created", actor, "{}", "", "public"},
		{"ci_result", "", `{"result": "passed"}`, "https://example.test/run/1", "internal"},
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("expected %v, got %v", want, got)
	}
}
