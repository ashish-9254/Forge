package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func int32p(n int32) *int32 { return &n }
func boolp(b bool) *bool    { return &b }

func TestUpdateTaskChangesOnlyWhatIsGivenAndClearsWhatIsEmpty(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	m := mustMilestone(t, s, p.ID, "Beta", "")
	reviewer := uuid.NewString()
	task, err := s.InsertTask(ctx, NewTask{
		ID: uuid.NewString(), ProjectID: p.ID, Title: "Old", Description: "text", AcceptanceCriteria: "1. ok",
		Priority: "low", Type: "chore", ReviewerID: reviewer, CreatorID: uuid.NewString(), MilestoneID: m.ID,
		DueDate: "2027-03-14", Estimate: 3,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.UpdateTask(ctx, task.ID, TaskUpdate{Title: strp("New"), Priority: strp("urgent")})
	if err != nil || got.Title != "New" || got.Priority != "urgent" || got.Description != "text" ||
		got.ReviewerID != reviewer || got.MilestoneID != m.ID || got.DueDate != "2027-03-14" || got.Estimate != 3 ||
		got.State != "backlog" || got.Type != "chore" {
		t.Fatalf("only the title and priority should change, got %+v, %v", got, err)
	}

	cleared, err := s.UpdateTask(ctx, task.ID, TaskUpdate{
		Description: strp(""), AcceptanceCriteria: strp(""), ReviewerID: strp(""), MilestoneID: strp(""),
		DueDate: strp(""), Estimate: int32p(0),
	})
	if err != nil || cleared.Description != "" || cleared.AcceptanceCriteria != "" || cleared.ReviewerID != "" ||
		cleared.MilestoneID != "" || cleared.DueDate != "" || cleared.Estimate != 0 || cleared.Title != "New" {
		t.Fatalf("expected the optional fields to be cleared, got %+v, %v", cleared, err)
	}

	moved, err := s.UpdateTask(ctx, task.ID, TaskUpdate{
		State: strp("blocked"), PreviousState: strp("todo"), Type: strp("bug"), Estimate: int32p(8), DueDate: strp("2027-05-01"),
	})
	if err != nil || moved.State != "blocked" || moved.Type != "bug" || moved.Estimate != 8 || moved.DueDate != "2027-05-01" {
		t.Fatalf("unexpected result %+v, %v", moved, err)
	}
	if prev, err := s.TaskPreviousState(ctx, task.ID); err != nil || prev != "todo" {
		t.Fatalf("expected the previous state todo, got %q, %v", prev, err)
	}
	if _, err := s.UpdateTask(ctx, task.ID, TaskUpdate{State: strp("todo"), PreviousState: strp("")}); err != nil {
		t.Fatal(err)
	}
	if prev, err := s.TaskPreviousState(ctx, task.ID); err != nil || prev != "" {
		t.Fatalf("expected the previous state to be cleared, got %q, %v", prev, err)
	}

	if _, err := s.UpdateTask(ctx, uuid.NewString(), TaskUpdate{Title: strp("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := s.TaskPreviousState(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestReplaceTaskLabels(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	a, b, c := mustLabel(t, s, p.ID, "a", ""), mustLabel(t, s, p.ID, "b", ""), mustLabel(t, s, p.ID, "c", "")
	task := mustTask(t, s, p.ID, "T")
	names := func() []string {
		t.Helper()
		got, err := s.TaskLabels(ctx, []string{task.ID})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range got[task.ID] {
			out = append(out, l.Name)
		}
		return out
	}

	for _, step := range []struct {
		set  []string
		want []string
	}{{[]string{a.ID, b.ID}, []string{"a", "b"}}, {[]string{c.ID}, []string{"c"}}, {nil, nil}} {
		if err := s.ReplaceTaskLabels(ctx, task.ID, step.set); err != nil {
			t.Fatal(err)
		}
		if got := names(); !slices.Equal(got, step.want) {
			t.Fatalf("expected labels %v, got %v", step.want, got)
		}
	}
}

func TestChecklistItems(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "With a checklist")
	var items []Subtask
	for _, text := range []string{"first", "second", "third"} {
		item, err := s.AddSubtask(ctx, task.ID, text)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	if items[0].Position != 1 || items[1].Position != 2 || items[2].Position != 3 || items[0].Done {
		t.Fatalf("items should be appended with positions 1, 2, 3, got %+v", items)
	}
	if n, err := s.CountSubtasks(ctx, task.ID); err != nil || n != 3 {
		t.Fatalf("expected 3 items, got %d, %v", n, err)
	}

	updated, err := s.UpdateSubtask(ctx, items[1].ID, strp("2nd"), boolp(true))
	if err != nil || updated.Text != "2nd" || !updated.Done {
		t.Fatalf("unexpected update %+v, %v", updated, err)
	}
	if err := s.SetSubtaskOrder(ctx, task.ID, []string{items[2].ID, items[0].ID, items[1].ID}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Subtasks(ctx, task.ID)
	if err != nil || len(list) != 3 || list[0].Text != "third" || list[0].Position != 1 ||
		list[1].Text != "first" || list[2].Text != "2nd" || list[2].Position != 3 {
		t.Fatalf("expected third, first, 2nd in positions 1..3, got %+v, %v", list, err)
	}

	found, owner, err := s.FindSubtask(ctx, items[0].ID)
	if err != nil || owner != task.ID || found.Text != "first" {
		t.Fatalf("expected the item and its task, got %+v, %s, %v", found, owner, err)
	}
	if err := s.DeleteSubtask(ctx, items[0].ID); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"deleting it again": s.DeleteSubtask(ctx, items[0].ID),
		"finding it":        func() error { _, _, err := s.FindSubtask(ctx, items[0].ID); return err }(),
		"updating it":       func() error { _, err := s.UpdateSubtask(ctx, items[0].ID, strp("x"), nil); return err }(),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: expected ErrNotFound, got %v", name, err)
		}
	}
}

func TestDependencies(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	a, b := mustTask(t, s, p.ID, "A"), mustTask(t, s, p.ID, "B")

	if added, err := s.AddDependency(ctx, a.ID, b.ID); err != nil || !added {
		t.Fatalf("expected the link to be added, got %v, %v", added, err)
	}
	if added, err := s.AddDependency(ctx, a.ID, b.ID); err != nil || added {
		t.Fatalf("adding it again should add nothing, got %v, %v", added, err)
	}
	edges, err := s.ProjectDependencies(ctx, p.ID)
	if err != nil || len(edges) != 1 || edges[0] != [2]string{a.ID, b.ID} {
		t.Fatalf("expected the one edge, got %v, %v", edges, err)
	}
	if removed, err := s.RemoveDependency(ctx, a.ID, b.ID); err != nil || !removed {
		t.Fatalf("expected the link to be removed, got %v, %v", removed, err)
	}
	if removed, err := s.RemoveDependency(ctx, a.ID, b.ID); err != nil || removed {
		t.Fatalf("removing it again should remove nothing, got %v, %v", removed, err)
	}
	if edges, err := s.ProjectDependencies(ctx, p.ID); err != nil || len(edges) != 0 {
		t.Fatalf("expected no edges, got %v, %v", edges, err)
	}
}

func TestSearchTasks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))
	member := uuid.NewString()
	if err := s.AddProjectMember(ctx, p.ID, member, "developer"); err != nil {
		t.Fatal(err)
	}
	both := mustTask(t, s, p.ID, "Draw the campus map")
	mustTask(t, s, p.ID, "Draw a logo")
	percent := mustTask(t, s, p.ID, "Growth is 100% done")
	mustTask(t, s, p.ID, "Growth is 1000 done")
	viaText := mustTask(t, s, p.ID, "Unrelated title")
	mustExec(t, s, `update tasks set description = 'Needs the campus gate' where id = $1::uuid`, viaText.ID)
	elsewhere := mustTask(t, s, q.ID, "Draw the campus map too")

	find := func(f TaskSearch) []string {
		t.Helper()
		f.Limit = 100
		tasks, err := s.SearchTasks(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		titles := titlesOf(tasks)
		slices.Sort(titles)
		return titles
	}

	if got := find(TaskSearch{ProjectID: p.ID, All: true, Words: []string{"draw", "CAMPUS"}}); !slices.Equal(got, []string{"Draw the campus map"}) {
		t.Fatalf("every word must match, ignoring case, got %v", got)
	}
	if got := find(TaskSearch{ProjectID: p.ID, All: true, Words: []string{"campus"}}); !slices.Equal(got, []string{"Draw the campus map", "Unrelated title"}) {
		t.Fatalf("a description match counts too, got %v", got)
	}
	if got := find(TaskSearch{ProjectID: p.ID, All: true, Words: []string{"100%"}}); !slices.Equal(got, []string{"Growth is 100% done"}) {
		t.Fatalf("a percent sign must match literally, got %v", got)
	}
	if got := find(TaskSearch{ProjectID: p.ID, All: true, Words: []string{"_"}}); len(got) != 0 {
		t.Fatalf("an underscore must match literally, got %v", got)
	}
	if got := find(TaskSearch{ProjectID: p.ID, All: true, Words: []string{percent.Key()}}); !slices.Equal(got, []string{"Growth is 100% done"}) {
		t.Fatalf("a key should find its task, got %v", got)
	}
	if got := find(TaskSearch{MemberID: member, Words: []string{"campus", "map"}}); !slices.Equal(got, []string{"Draw the campus map"}) {
		t.Fatalf("a member should reach only their own projects, got %v", got)
	}
	if got := find(TaskSearch{All: true, Words: []string{"campus", "map"}}); !slices.Contains(got, "Draw the campus map") || !slices.Contains(got, "Draw the campus map too") {
		t.Fatalf("an admin search should reach every project, got %v", got)
	}

	ranked, err := s.SearchTasks(ctx, TaskSearch{ProjectID: p.ID, All: true, Words: []string{both.Key()}, Exact: both.Key(), Limit: 10})
	if err != nil || len(ranked) == 0 || ranked[0].ID != both.ID {
		t.Fatalf("an exact key match should come first, got %v, %v", titlesOf(ranked), err)
	}
	_ = elsewhere
}

func TestDeletingAChecklistItemClosesTheGap(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "With a checklist")
	var items []Subtask
	for _, text := range []string{"a", "b", "c"} {
		item, err := s.AddSubtask(ctx, task.ID, text)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}

	if err := s.DeleteSubtask(ctx, items[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseSubtaskGaps(ctx, task.ID); err != nil {
		t.Fatal(err)
	}

	list, err := s.Subtasks(ctx, task.ID)
	if err != nil || len(list) != 2 || list[0].Text != "b" || list[0].Position != 1 || list[1].Text != "c" || list[1].Position != 2 {
		t.Fatalf("expected b and c at positions 1 and 2, got %+v, %v", list, err)
	}
}
