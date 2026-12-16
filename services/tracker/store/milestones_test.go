package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func mustMilestone(t *testing.T, s *Store, projectID, name, due string) Milestone {
	t.Helper()
	m, err := s.InsertMilestone(context.Background(), Milestone{
		ID: uuid.NewString(), ProjectID: projectID, Name: name, DueDate: due,
	})
	if err != nil {
		t.Fatalf("insert milestone %q: %v", name, err)
	}
	return m
}

func TestMilestonesAreListedByDueDateWithUndatedLast(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))
	mustMilestone(t, s, p.ID, "Later", "2027-02-01")
	sooner := mustMilestone(t, s, p.ID, "Sooner", "2027-01-01")
	mustMilestone(t, s, p.ID, "Undated", "")

	list, err := s.ListMilestones(context.Background(), p.ID)

	if err != nil || len(list) != 3 {
		t.Fatalf("expected three milestones, got %+v, %v", list, err)
	}
	if list[0].Name != "Sooner" || list[1].Name != "Later" || list[2].Name != "Undated" {
		t.Fatalf("expected Sooner, Later, Undated, got %+v", list)
	}
	if sooner.DueDate != "2027-01-01" || list[2].DueDate != "" || list[0].ProjectID != p.ID ||
		list[0].TotalTasks != 0 || list[0].DoneTasks != 0 {
		t.Fatalf("unexpected fields %+v", list)
	}
}

func TestMilestoneCountsLeaveOutCancelledTasks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	m := mustMilestone(t, s, p.ID, "Beta", "")
	for _, state := range []string{"backlog", "done", "done", "cancelled"} {
		task, err := s.InsertTask(ctx, NewTask{
			ID: uuid.NewString(), ProjectID: p.ID, Title: state, Priority: "medium", Type: "feature",
			CreatorID: uuid.NewString(), MilestoneID: m.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, s, `update tasks set state = $2 where id = $1::uuid`, task.ID, state)
	}

	got, err := s.FindMilestone(ctx, m.ID)

	if err != nil || got.TotalTasks != 3 || got.DoneTasks != 2 {
		t.Fatalf("expected 3 tasks of which 2 done (the cancelled one left out), got %+v, %v", got, err)
	}
}

func TestMilestoneUpdate(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	m := mustMilestone(t, s, p.ID, "Beta", "2027-02-01")

	renamed, err := s.UpdateMilestone(ctx, m.ID, strp("Beta release"), nil)
	if err != nil || renamed.Name != "Beta release" || renamed.DueDate != "2027-02-01" {
		t.Fatalf("a rename should keep the date, got %+v, %v", renamed, err)
	}
	moved, err := s.UpdateMilestone(ctx, m.ID, nil, strp("2027-03-01"))
	if err != nil || moved.Name != "Beta release" || moved.DueDate != "2027-03-01" {
		t.Fatalf("a new date should keep the name, got %+v, %v", moved, err)
	}
	cleared, err := s.UpdateMilestone(ctx, m.ID, nil, strp(""))
	if err != nil || cleared.DueDate != "" || cleared.Name != "Beta release" {
		t.Fatalf("an empty date should clear it, got %+v, %v", cleared, err)
	}
	same, err := s.UpdateMilestone(ctx, m.ID, nil, nil)
	if err != nil || same != cleared {
		t.Fatalf("changing nothing should return the same milestone, got %+v, %v", same, err)
	}
	if _, err := s.UpdateMilestone(ctx, uuid.NewString(), strp("x"), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for a missing milestone, got %v", err)
	}
}

func TestMilestoneNamesAreUniquePerProjectIgnoringCase(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))
	mustMilestone(t, s, p.ID, "Beta", "")
	mustMilestone(t, s, q.ID, "Beta", "") // the same name in another project is fine

	_, err := s.InsertMilestone(context.Background(), Milestone{ID: uuid.NewString(), ProjectID: p.ID, Name: "BETA"})

	if !errors.Is(err, ErrNameTaken) {
		t.Fatalf("expected ErrNameTaken, got %v", err)
	}
	// The failed statement leaves this transaction unusable, so the test ends here.
}
