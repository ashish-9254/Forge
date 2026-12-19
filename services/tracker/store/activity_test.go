package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestListProjectActivityIsNewestFirstAndSpansTheProject(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	other := mustInsert(t, s, newProject(newKey()))
	a := mustTask(t, s, p.ID, "A")
	b := mustTask(t, s, p.ID, "B")
	elsewhere := mustTask(t, s, other.ID, "Elsewhere")
	actor := uuid.NewString()
	add := func(taskID, kind, visibility string) {
		t.Helper()
		e := TimelineEntry{TaskID: taskID, ActorID: actor, Type: kind, Visibility: visibility}
		if err := s.AddTimelineEntry(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(a.ID, "one", "public")
	add(b.ID, "two", "internal")
	add(a.ID, "three", "public")
	add(elsewhere.ID, "other_project", "public")
	add(b.ID, "four", "public")

	all, err := s.ListProjectActivity(ctx, ActivityFilter{ProjectID: p.ID, Internal: true, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(all), []string{"four", "three", "two", "one"}) {
		t.Fatalf("expected this project's entries, newest first, got %v, %v", timelineTypes(all), err)
	}
	if all[0].TaskKey != b.Key() || all[1].TaskKey != a.Key() {
		t.Fatalf("each entry must carry its task's key, got %s and %s", all[0].TaskKey, all[1].TaskKey)
	}
	public, err := s.ListProjectActivity(ctx, ActivityFilter{ProjectID: p.ID, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(public), []string{"four", "three", "one"}) {
		t.Fatalf("internal entries must be left out, got %v, %v", timelineTypes(public), err)
	}

	since := all[2].CreatedAt // the entry "two": included, and nothing older
	recent, err := s.ListProjectActivity(ctx, ActivityFilter{ProjectID: p.ID, Internal: true, Since: &since, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(recent), []string{"four", "three", "two"}) {
		t.Fatalf("expected the entries since then, got %v, %v", timelineTypes(recent), err)
	}

	first, err := s.ListProjectActivity(ctx, ActivityFilter{ProjectID: p.ID, Internal: true, Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("expected a page of 2, got %v, %v", timelineTypes(first), err)
	}
	cursor := &TimelineCursor{At: first[1].CreatedAt, ID: first[1].ID}
	rest, err := s.ListProjectActivity(ctx, ActivityFilter{ProjectID: p.ID, Internal: true, Before: cursor, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(rest), []string{"two", "one"}) {
		t.Fatalf("expected the older entries after the cursor, got %v, %v", timelineTypes(rest), err)
	}
}
