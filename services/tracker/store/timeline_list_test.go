package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func timelineTypes(rows []TimelineRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Type)
	}
	return out
}

func TestListTimelineHidesInternalEntriesAndPages(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Watched")
	other := mustTask(t, s, p.ID, "Someone else's")
	actor := uuid.NewString()
	add := func(taskID, kind, visibility string) {
		t.Helper()
		e := TimelineEntry{TaskID: taskID, ActorID: actor, Type: kind, Visibility: visibility, Data: map[string]any{"n": kind}}
		if err := s.AddTimelineEntry(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(task.ID, "created", "public")
	add(task.ID, "agent_note", "internal")
	add(task.ID, "handoff", "public")
	add(task.ID, "ci_result", "public")
	add(other.ID, "created", "public")

	all, err := s.ListTimeline(ctx, TimelineFilter{TaskID: task.ID, Internal: true, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(all), []string{"created", "agent_note", "handoff", "ci_result"}) {
		t.Fatalf("expected every entry of this task only, in order, got %v, %v", timelineTypes(all), err)
	}
	if all[0].TaskKey != task.Key() || all[0].ActorID != actor || all[1].Data["n"] != "agent_note" || all[1].Visibility != "internal" {
		t.Fatalf("unexpected first entries %+v", all[:2])
	}

	public, err := s.ListTimeline(ctx, TimelineFilter{TaskID: task.ID, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(public), []string{"created", "handoff", "ci_result"}) {
		t.Fatalf("internal entries must be left out, got %v, %v", timelineTypes(public), err)
	}

	first, err := s.ListTimeline(ctx, TimelineFilter{TaskID: task.ID, Internal: true, Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("expected a page of 2, got %v, %v", timelineTypes(first), err)
	}
	cursor := &TimelineCursor{At: first[1].CreatedAt, ID: first[1].ID}
	rest, err := s.ListTimeline(ctx, TimelineFilter{TaskID: task.ID, Internal: true, After: cursor, Limit: 10})
	if err != nil || !slices.Equal(timelineTypes(rest), []string{"handoff", "ci_result"}) {
		t.Fatalf("expected the rest after the cursor, got %v, %v", timelineTypes(rest), err)
	}
}
