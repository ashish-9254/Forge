package server

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

func timelineOf(sc scene, ctx context.Context, task string, size int32, token string) (*trackerpb.ListTimelineResponse, error) {
	return sc.srv.ListTimeline(ctx, &trackerpb.ListTimelineRequest{Task: task, PageSize: size, PageToken: token})
}

func timelineTypes(resp *trackerpb.ListTimelineResponse) []string {
	var out []string
	for _, e := range resp.GetEvents() {
		out = append(out, e.GetType())
	}
	return out
}

func TestTheTimelineShowsAHandoffWithNamesAndTheNote(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	note := "Start with the tiles " + taskID(task)[:8]
	if _, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, note); err != nil {
		t.Fatalf("handoff: %v", err)
	}

	resp, err := timelineOf(sc, developerOf(sc.aman), keyOf(task), 0, "")
	if err != nil {
		t.Fatalf("list timeline: %v", err)
	}
	if got := timelineTypes(resp); !slices.Equal(got, []string{"created", "handoff", "state_changed"}) {
		t.Fatalf("unexpected entries %v", got)
	}
	ev := resp.GetEvents()[1]
	data := ev.GetData().AsMap()
	if ev.GetActor().GetDisplayName() != "Riya" || ev.GetTaskKey() != keyOf(task) || ev.GetTaskId() != taskID(task) ||
		ev.GetVisibility() != trackerpb.Visibility_VISIBILITY_PUBLIC || ev.GetCreatedAt() == nil || ev.GetId() == "" {
		t.Fatalf("unexpected entry %v", ev)
	}
	if data["to_name"] != "Aman" || data["to_id"] != idOf(sc.aman) || data["note"] != note || data["handoff_id"] == "" {
		t.Fatalf("unexpected handoff data %v", data)
	}
	moved := resp.GetEvents()[2].GetData().AsMap()
	if moved["from"] != "backlog" || moved["to"] != "todo" {
		t.Fatalf("unexpected state data %v", moved)
	}
}

func TestInternalTimelineEntriesAreOnlyForMentorsAndAdmins(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asMentor)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	entry := store.TimelineEntry{TaskID: taskID(task), ActorID: idOf(sc.riya), Type: "internal_note", Visibility: "internal"}
	if err := sc.db.Store().AddTimelineEntry(context.Background(), entry); err != nil {
		t.Fatal(err)
	}

	everything := []string{"created", "internal_note"}
	allowed := []struct {
		name string
		ctx  context.Context
		want []string
	}{
		{"the project mentor", mentorOf(sc.riya), everything},
		{"an admin", adminCtx(sc.admin), everything},
		{"a mentor who is also a developer", mentorOf(sc.kiran), everything},
		{"a developer", developerOf(sc.aman), []string{"created"}},
	}
	for _, c := range allowed {
		resp, err := timelineOf(sc, c.ctx, keyOf(task), 0, "")
		if err != nil || !slices.Equal(timelineTypes(resp), c.want) {
			t.Errorf("%s: expected %v, got %v, %v", c.name, c.want, timelineTypes(resp), err)
		}
	}

	_, err := timelineOf(sc, mentorOf(sc.sana), keyOf(task), 0, "")
	wantCode(t, err, codes.NotFound) // not a member: the same answer as for a missing task
	_, err = timelineOf(sc, mentorOf(sc.sana), "ZZZ-9999", 0, "")
	wantCode(t, err, codes.NotFound)
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	_, err = timelineOf(sc, writeOnly, keyOf(task), 0, "")
	wantCode(t, err, codes.PermissionDenied)
}

func TestListTimelinePagesInOrderWithoutRepeats(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	want := []string{"created"}
	for _, kind := range []string{"n1", "n2", "n3", "n4", "n5"} {
		entry := store.TimelineEntry{TaskID: taskID(task), ActorID: idOf(sc.riya), Type: kind}
		if err := sc.db.Store().AddTimelineEntry(context.Background(), entry); err != nil {
			t.Fatal(err)
		}
		want = append(want, kind)
	}

	var got []string
	token := ""
	for pages := 0; pages < 10; pages++ {
		resp, err := timelineOf(sc, mentorOf(sc.riya), keyOf(task), 2, token)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		if len(resp.GetEvents()) > 2 {
			t.Fatalf("a page holds at most 2 entries, got %d", len(resp.GetEvents()))
		}
		got = append(got, timelineTypes(resp)...)
		token = resp.GetNextPageToken()
		if token == "" {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("expected %v across the pages, got %v", want, got)
	}

	_, err := timelineOf(sc, mentorOf(sc.riya), keyOf(task), 0, "not-a-token")
	wantCode(t, err, codes.InvalidArgument)
	_, err = timelineOf(sc, mentorOf(sc.riya), keyOf(task), -1, "")
	wantCode(t, err, codes.InvalidArgument)
	_, err = timelineOf(sc, mentorOf(sc.riya), "not a key", 0, "")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for a bad task, got %v", err)
	}
}
