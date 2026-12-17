package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestAHandoffIsSavedAndTheAssigneeAndStateFollow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Hand me over")
	from, to := uuid.NewString(), uuid.NewString()

	saved, err := s.InsertHandoff(ctx, Handoff{ID: uuid.NewString(), TaskID: task.ID, FromID: from, ToID: to, Note: "Start with the tiles"})
	if err != nil || saved.CreatedAt.IsZero() {
		t.Fatalf("unexpected result %+v, %v", saved, err)
	}
	if _, err := s.InsertHandoff(ctx, Handoff{ID: uuid.NewString(), TaskID: task.ID, FromID: from, ToID: to}); err != nil {
		t.Fatal(err)
	}
	var withoutNote, withNote int
	err = s.q.QueryRow(ctx, `
		select count(*) filter (where note is null), count(*) filter (where note = 'Start with the tiles')
		from handoffs where task_id = $1::uuid`, task.ID).Scan(&withoutNote, &withNote)
	if err != nil || withoutNote != 1 || withNote != 1 {
		t.Fatalf("expected one handoff with a note and one without, got %d and %d, %v", withNote, withoutNote, err)
	}

	todo := "todo"
	got, err := s.SetTaskAssignee(ctx, task.ID, to, &todo)
	if err != nil || got.AssigneeID != to || got.State != "todo" {
		t.Fatalf("expected the assignee and the Todo state, got %+v, %v", got, err)
	}
	got, err = s.SetTaskAssignee(ctx, task.ID, from, nil)
	if err != nil || got.AssigneeID != from || got.State != "todo" {
		t.Fatalf("a nil state must leave the state alone, got %+v, %v", got, err)
	}
	if _, err := s.SetTaskAssignee(ctx, uuid.NewString(), to, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
