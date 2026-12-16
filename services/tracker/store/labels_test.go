package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func mustLabel(t *testing.T, s *Store, projectID, name, color string) Label {
	t.Helper()
	l, err := s.InsertLabel(context.Background(), Label{ID: uuid.NewString(), ProjectID: projectID, Name: name, Color: color})
	if err != nil {
		t.Fatalf("insert label %q: %v", name, err)
	}
	return l
}

func TestLabelsAreListedByNameIgnoringCase(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	mustLabel(t, s, p.ID, "docs", "")
	bug := mustLabel(t, s, p.ID, "Bug", "#ff0000")
	mustLabel(t, s, p.ID, "alpha", "")

	list, err := s.ListLabels(ctx, p.ID)

	if err != nil || len(list) != 3 {
		t.Fatalf("expected three labels, got %+v, %v", list, err)
	}
	if list[0].Name != "alpha" || list[1].Name != "Bug" || list[2].Name != "docs" {
		t.Fatalf("expected alpha, Bug, docs, got %+v", list)
	}
	if list[1].Color != "#ff0000" || list[0].Color != "" || list[1].ProjectID != p.ID {
		t.Fatalf("unexpected fields %+v", list)
	}
	if got, err := s.FindLabel(ctx, bug.ID); err != nil || got != bug {
		t.Fatalf("expected to find the label again, got %+v, %v", got, err)
	}
	if _, err := s.FindLabel(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestLabelUpdate(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	l := mustLabel(t, s, p.ID, "bug", "#ff0000")

	renamed, err := s.UpdateLabel(ctx, l.ID, strp("defect"), nil)
	if err != nil || renamed.Name != "defect" || renamed.Color != "#ff0000" {
		t.Fatalf("a rename should keep the color, got %+v, %v", renamed, err)
	}
	recolored, err := s.UpdateLabel(ctx, l.ID, nil, strp("#00ff00"))
	if err != nil || recolored.Name != "defect" || recolored.Color != "#00ff00" {
		t.Fatalf("a new color should keep the name, got %+v, %v", recolored, err)
	}
	cleared, err := s.UpdateLabel(ctx, l.ID, nil, strp(""))
	if err != nil || cleared.Color != "" {
		t.Fatalf("an empty color should clear it, got %+v, %v", cleared, err)
	}
	if _, err := s.UpdateLabel(ctx, uuid.NewString(), strp("x"), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for a missing label, got %v", err)
	}
}

func TestLabelNamesAreUniquePerProjectIgnoringCase(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))
	mustLabel(t, s, p.ID, "bug", "")
	mustLabel(t, s, q.ID, "bug", "") // the same name in another project is fine

	_, err := s.InsertLabel(context.Background(), Label{ID: uuid.NewString(), ProjectID: p.ID, Name: "BUG"})

	if !errors.Is(err, ErrNameTaken) {
		t.Fatalf("expected ErrNameTaken, got %v", err)
	}
	// The failed statement leaves this transaction unusable, so the test ends here.
}

func TestLabelsInProjectCountsOnlyThatProjectsLabels(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	q := mustInsert(t, s, newProject(newKey()))
	a, b := mustLabel(t, s, p.ID, "a", ""), mustLabel(t, s, p.ID, "b", "")
	c := mustLabel(t, s, q.ID, "c", "")

	both, err := s.LabelsInProject(ctx, p.ID, []string{a.ID, b.ID, c.ID})
	if err != nil || both != 2 {
		t.Fatalf("expected 2 of the 3 labels to belong to the project, got %d, %v", both, err)
	}
	if none, err := s.LabelsInProject(ctx, p.ID, nil); err != nil || none != 0 {
		t.Fatalf("no ids should count 0, got %d, %v", none, err)
	}
}

func TestDeletingALabelDetachesItFromTasks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	l := mustLabel(t, s, p.ID, "bug", "")
	task := mustTask(t, s, p.ID, "Fix it")
	if err := s.AddTaskLabels(ctx, task.ID, []string{l.ID}); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteLabel(ctx, l.ID); err != nil {
		t.Fatal(err)
	}

	labels, err := s.TaskLabels(ctx, []string{task.ID})
	if err != nil || len(labels[task.ID]) != 0 {
		t.Fatalf("the task should have no labels, got %+v, %v", labels, err)
	}
	if _, err := s.FindLabel(ctx, l.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the label should be gone, got %v", err)
	}
	if err := s.DeleteLabel(ctx, l.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting it again should say not found, got %v", err)
	}
}
