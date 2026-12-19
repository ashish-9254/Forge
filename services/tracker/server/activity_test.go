package server

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"google.golang.org/grpc/codes"

	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

func activityOf(sc scene, ctx context.Context, project string, since *timestamppb.Timestamp, size int32, token string) (*trackerpb.ListProjectActivityResponse, error) {
	return sc.srv.ListProjectActivity(ctx, &trackerpb.ListProjectActivityRequest{Project: project, Since: since, PageSize: size, PageToken: token})
}

func activityTypes(resp *trackerpb.ListProjectActivityResponse) []string {
	var out []string
	for _, e := range resp.GetEvents() {
		out = append(out, e.GetType())
	}
	return out
}

// busyProject makes two tasks and hands the first to Aman, so the feed has four public entries.
func busyProject(t *testing.T, sc scene) (first, second *trackerpb.Task) {
	t.Helper()
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	first = newTask(t, sc, nil)
	second = newTask(t, sc, nil)
	if _, err := handoffTo(sc, mentorOf(sc.riya), keyOf(first), sc.aman, "go"); err != nil {
		t.Fatalf("handoff: %v", err)
	}
	return first, second
}

func TestProjectActivityListsEveryTaskNewestFirst(t *testing.T) {
	sc := newScene(t)
	first, second := busyProject(t, sc)

	resp, err := activityOf(sc, developerOf(sc.aman), sc.key, nil, 0, "")
	if err != nil {
		t.Fatalf("list activity: %v", err)
	}
	if got := activityTypes(resp); !slices.Equal(got, []string{"state_changed", "handoff", "created", "created"}) {
		t.Fatalf("unexpected entries %v", got)
	}
	ev := resp.GetEvents()
	if ev[0].GetTaskKey() != keyOf(first) || ev[1].GetTaskKey() != keyOf(first) || ev[2].GetTaskKey() != keyOf(second) || ev[3].GetTaskKey() != keyOf(first) {
		t.Fatalf("each entry must carry its task's key, got %s %s %s %s", ev[0].GetTaskKey(), ev[1].GetTaskKey(), ev[2].GetTaskKey(), ev[3].GetTaskKey())
	}
	if ev[1].GetActor().GetDisplayName() != "Riya" || ev[1].GetData().AsMap()["to_name"] != "Aman" || ev[1].GetLinkUrl() != "" && ev[1].GetTaskId() == "" {
		t.Fatalf("unexpected handoff entry %v", ev[1])
	}
	if resp.GetNextPageToken() != "" {
		t.Fatalf("everything fit on one page, got a token %q", resp.GetNextPageToken())
	}
}

func TestInternalActivityIsOnlyForMentorsAndAdmins(t *testing.T) {
	sc := newScene(t)
	first, _ := busyProject(t, sc)
	entry := store.TimelineEntry{TaskID: taskID(first), ActorID: idOf(sc.riya), Type: "internal_note", Visibility: "internal"}
	if err := sc.db.Store().AddTimelineEntry(context.Background(), entry); err != nil {
		t.Fatal(err)
	}

	asDev, err := activityOf(sc, developerOf(sc.aman), sc.key, nil, 0, "")
	if err != nil || slices.Contains(activityTypes(asDev), "internal_note") || len(asDev.GetEvents()) != 4 {
		t.Fatalf("a developer must not see internal entries, got %v, %v", activityTypes(asDev), err)
	}
	for name, ctx := range map[string]context.Context{"the project mentor": mentorOf(sc.riya), "an admin": adminCtx(sc.admin)} {
		resp, err := activityOf(sc, ctx, sc.key, nil, 0, "")
		if err != nil || activityTypes(resp)[0] != "internal_note" || len(resp.GetEvents()) != 5 {
			t.Errorf("%s sees the internal entry, newest first, got %v, %v", name, activityTypes(resp), err)
		}
	}
}

func TestProjectActivityHonoursSinceAndPages(t *testing.T) {
	sc := newScene(t)
	busyProject(t, sc)
	all, err := activityOf(sc, developerOf(sc.aman), sc.key, nil, 0, "")
	if err != nil || len(all.GetEvents()) != 4 {
		t.Fatalf("expected 4 entries, got %v, %v", activityTypes(all), err)
	}

	recent, err := activityOf(sc, developerOf(sc.aman), sc.key, all.GetEvents()[1].GetCreatedAt(), 0, "")
	if err != nil || !slices.Equal(activityTypes(recent), activityTypes(all)[:2]) {
		t.Fatalf("since is inclusive: expected the newest 2, got %v, %v", activityTypes(recent), err)
	}
	future, err := activityOf(sc, developerOf(sc.aman), sc.key, timestamppb.New(all.GetEvents()[0].GetCreatedAt().AsTime().Add(1e9)), 0, "")
	if err != nil || len(future.GetEvents()) != 0 {
		t.Fatalf("expected nothing after the newest entry, got %v, %v", activityTypes(future), err)
	}

	var ids []string
	token := ""
	for pages := 0; pages < 10; pages++ {
		resp, err := activityOf(sc, developerOf(sc.aman), sc.key, nil, 3, token)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		for _, e := range resp.GetEvents() {
			ids = append(ids, e.GetId())
		}
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	var want []string
	for _, e := range all.GetEvents() {
		want = append(want, e.GetId())
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("expected every entry once, newest first, across the pages, got %v", ids)
	}
}

func TestProjectActivityAccessAndInput(t *testing.T) {
	sc := newScene(t)
	busyProject(t, sc)

	_, err := activityOf(sc, mentorOf(sc.sana), sc.key, nil, 0, "")
	wantCode(t, err, codes.NotFound)
	_, err = activityOf(sc, mentorOf(sc.riya), "ZZZNOPE", nil, 0, "")
	wantCode(t, err, codes.NotFound)
	_, err = activityOf(sc, mentorOf(sc.riya), "", nil, 0, "")
	wantCode(t, err, codes.InvalidArgument)
	_, err = activityOf(sc, mentorOf(sc.riya), sc.key, nil, 0, "not-a-token")
	wantCode(t, err, codes.InvalidArgument)
	_, err = activityOf(sc, mentorOf(sc.riya), sc.key, nil, -1, "")
	wantCode(t, err, codes.InvalidArgument)
	_, err = activityOf(sc, mentorOf(sc.riya), sc.key, &timestamppb.Timestamp{Seconds: 1_000_000_000_000}, 0, "")
	wantCode(t, err, codes.InvalidArgument)
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	_, err = activityOf(sc, writeOnly, sc.key, nil, 0, "")
	wantCode(t, err, codes.PermissionDenied)

	archiveProject(t, sc)
	resp, err := activityOf(sc, developerOf(sc.aman), sc.key, nil, 0, "")
	if err != nil || len(resp.GetEvents()) != 4 {
		t.Fatalf("an archived project can still be read, got %v, %v", activityTypes(resp), err)
	}
}
