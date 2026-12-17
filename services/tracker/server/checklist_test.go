package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	trackerpb "tracker/gen/go/tracker"
)

func checklistTexts(t *testing.T, sc scene, key string) []string {
	t.Helper()
	got, err := getTask(sc, mentorOf(sc.riya), key)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for i, st := range got.GetSubtasks() {
		if int(st.GetPosition()) != i+1 {
			t.Fatalf("positions should be 1, 2, 3... in order, got %v", got.GetSubtasks())
		}
		texts = append(texts, st.GetText())
	}
	return texts
}

func TestTheChecklistFollowsItsRules(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	key := keyOf(task)
	assign(t, sc, taskID(task), idOf(sc.aman), "todo")
	add := func(ctx context.Context, text string) (*trackerpb.Subtask, error) {
		return sc.srv.AddSubtask(ctx, &trackerpb.AddSubtaskRequest{Task: key, Text: text})
	}

	first, err := add(mentorOf(sc.riya), "  Write tests ")
	if err != nil || first.GetText() != "Write tests" || first.GetPosition() != 1 || first.GetDone() {
		t.Fatalf("unexpected first item %v, %v", first, err)
	}
	second, err := add(developerOf(sc.aman), "Ship it") // the assignee may
	if err != nil || second.GetPosition() != 2 {
		t.Fatalf("unexpected second item %v, %v", second, err)
	}
	third, err := add(adminCtx(sc.admin), "Celebrate")
	if err != nil {
		t.Fatal(err)
	}
	_, err = add(developerOf(sc.kiran), "nope") // a developer who is not the assignee
	wantCode(t, err, codes.PermissionDenied)
	_, err = add(mentorOf(sc.sana), "nope")
	wantCode(t, err, codes.NotFound)
	_, err = add(callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), "nope")
	wantCode(t, err, codes.PermissionDenied)

	ticked, err := sc.srv.UpdateSubtask(developerOf(sc.aman), &trackerpb.UpdateSubtaskRequest{
		Id: second.GetId(), Done: ptr(true), Text: ptr("Ship it today"),
	})
	if err != nil || !ticked.GetDone() || ticked.GetText() != "Ship it today" || ticked.GetPosition() != 2 {
		t.Fatalf("expected the item ticked and renamed, got %v, %v", ticked, err)
	}
	_, err = sc.srv.UpdateSubtask(developerOf(sc.kiran), &trackerpb.UpdateSubtaskRequest{Id: second.GetId(), Done: ptr(false)})
	wantCode(t, err, codes.PermissionDenied)

	if _, err := sc.srv.UpdateSubtask(mentorOf(sc.riya), &trackerpb.UpdateSubtaskRequest{Id: third.GetId(), Position: ptr(int32(1))}); err != nil {
		t.Fatal(err)
	}
	if got := checklistTexts(t, sc, key); !slices.Equal(got, []string{"Celebrate", "Write tests", "Ship it today"}) {
		t.Fatalf("expected the third item moved to the front, got %v", got)
	}
	if _, err := sc.srv.UpdateSubtask(mentorOf(sc.riya), &trackerpb.UpdateSubtaskRequest{Id: third.GetId(), Position: ptr(int32(99))}); err != nil {
		t.Fatal(err)
	}
	if got := checklistTexts(t, sc, key); !slices.Equal(got, []string{"Write tests", "Ship it today", "Celebrate"}) {
		t.Fatalf("a position past the end means last, got %v", got)
	}

	del := func(ctx context.Context, id string) error {
		_, err := sc.srv.DeleteSubtask(ctx, &trackerpb.DeleteSubtaskRequest{Id: id})
		return err
	}
	wantCode(t, del(developerOf(sc.kiran), first.GetId()), codes.PermissionDenied)
	if err := del(developerOf(sc.aman), first.GetId()); err != nil {
		t.Fatal(err)
	}
	wantCode(t, del(developerOf(sc.aman), first.GetId()), codes.NotFound)
	wantCode(t, del(mentorOf(sc.sana), second.GetId()), codes.NotFound) // looks like a missing item
	if got := checklistTexts(t, sc, key); !slices.Equal(got[:2], []string{"Ship it today", "Celebrate"}) {
		t.Fatalf("expected the remaining items, got %v", got)
	}
}

func TestInvalidChecklistRequests(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	item, err := sc.srv.AddSubtask(mentorOf(sc.riya), &trackerpb.AddSubtaskRequest{Task: keyOf(task), Text: "one"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := mentorOf(sc.riya)
	missing := "00000000-0000-4000-8000-000000000001"
	add := func(task, text string) error {
		_, err := sc.srv.AddSubtask(ctx, &trackerpb.AddSubtaskRequest{Task: task, Text: text})
		return err
	}
	update := func(req *trackerpb.UpdateSubtaskRequest) error {
		_, err := sc.srv.UpdateSubtask(ctx, req)
		return err
	}

	wantCode(t, add(keyOf(task), "  "), codes.InvalidArgument)
	wantCode(t, add(keyOf(task), strings.Repeat("x", 201)), codes.InvalidArgument)
	wantCode(t, add(keyOf(task), "two\nlines"), codes.InvalidArgument)
	wantCode(t, add("hello", "x"), codes.InvalidArgument)
	wantCode(t, add(sc.key+"-99", "x"), codes.NotFound)
	wantCode(t, update(&trackerpb.UpdateSubtaskRequest{Id: "one"}), codes.InvalidArgument)
	wantCode(t, update(&trackerpb.UpdateSubtaskRequest{Id: missing, Done: ptr(true)}), codes.NotFound)
	wantCode(t, update(&trackerpb.UpdateSubtaskRequest{Id: item.GetId(), Position: ptr(int32(0))}), codes.InvalidArgument)
	wantCode(t, update(&trackerpb.UpdateSubtaskRequest{Id: item.GetId(), Text: ptr(" ")}), codes.InvalidArgument)
}

func TestAChecklistHasALimitAndArchivedProjectsAreReadOnly(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	id := taskID(task)
	execSQL(t, sc, `insert into subtasks (id, task_id, text, position)
		select gen_random_uuid(), $1::uuid, 'item', g from generate_series(1, 50) g`, id)

	_, err := sc.srv.AddSubtask(mentorOf(sc.riya), &trackerpb.AddSubtaskRequest{Task: id, Text: "the 51st"})
	wantCode(t, err, codes.FailedPrecondition)

	archiveProject(t, sc)
	_, err = sc.srv.AddSubtask(adminCtx(sc.admin), &trackerpb.AddSubtaskRequest{Task: id, Text: "too late"})
	wantCode(t, err, codes.FailedPrecondition)
}

// ---- dependencies ----

func twoTasks(t *testing.T, sc scene) (*trackerpb.Task, *trackerpb.Task) {
	t.Helper()
	a := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "A" })
	b := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "B" })
	return a, b
}

func link(sc scene, ctx context.Context, blocker, blocked string) error {
	_, err := sc.srv.AddDependency(ctx, &trackerpb.DependencyRequest{Blocker: blocker, Blocked: blocked})
	return err
}

func TestMentorsLinkTasksAndTheWaitingTaskShowsIt(t *testing.T) {
	sc := newScene(t)
	a, b := twoTasks(t, sc)
	ctx := mentorOf(sc.riya)

	if err := link(sc, ctx, keyOf(a), strings.ToLower(keyOf(b))); err != nil { // keys, any case
		t.Fatal(err)
	}
	if err := link(sc, ctx, taskID(a), taskID(b)); err != nil { // the same link again, by ids
		t.Fatalf("adding an existing link is fine: %v", err)
	}

	gotB, err := getTask(sc, ctx, keyOf(b))
	if err != nil || len(gotB.GetBlockedBy()) != 1 || gotB.GetBlockedBy()[0].GetKey() != keyOf(a) || !gotB.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("B should wait for A, got %v, %v", gotB, err)
	}
	gotA, err := getTask(sc, ctx, keyOf(a))
	if err != nil || len(gotA.GetBlocks()) != 1 || gotA.GetBlocks()[0].GetKey() != keyOf(b) || gotA.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("A should block B and wait for nothing, got %v, %v", gotA, err)
	}
	if n := timelineCount(t, sc, taskID(b), "dependency_added"); n != 1 {
		t.Fatalf("expected one dependency_added entry (the repeat adds none), got %d", n)
	}

	if err := removeLink(sc, ctx, keyOf(a), keyOf(b)); err != nil {
		t.Fatal(err)
	}
	if err := removeLink(sc, ctx, keyOf(a), keyOf(b)); err != nil {
		t.Fatalf("removing a missing link is fine: %v", err)
	}
	gotB, err = getTask(sc, ctx, keyOf(b))
	if err != nil || len(gotB.GetBlockedBy()) != 0 || gotB.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("B should wait for nothing now, got %v, %v", gotB, err)
	}
	if n := timelineCount(t, sc, taskID(b), "dependency_removed"); n != 1 {
		t.Fatalf("expected one dependency_removed entry, got %d", n)
	}
}

func removeLink(sc scene, ctx context.Context, blocker, blocked string) error {
	_, err := sc.srv.RemoveDependency(ctx, &trackerpb.DependencyRequest{Blocker: blocker, Blocked: blocked})
	return err
}

func TestDependencyRules(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	a, b := twoTasks(t, sc)
	c := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "C" })
	ctx := mentorOf(sc.riya)
	other := otherProject(t, sc)
	theirs, err := sc.srv.CreateTask(mentorOf(sc.sana), &trackerpb.CreateTaskRequest{Project: other, Title: "Theirs", Type: feature})
	if err != nil {
		t.Fatal(err)
	}

	wantCode(t, link(sc, ctx, keyOf(a), keyOf(a)), codes.InvalidArgument)                     // itself
	wantCode(t, link(sc, adminCtx(sc.admin), keyOf(a), keyOf(theirs)), codes.InvalidArgument) // another project
	wantCode(t, link(sc, ctx, keyOf(a), keyOf(theirs)), codes.NotFound)                       // one the caller cannot see
	wantCode(t, link(sc, ctx, keyOf(a), "hello"), codes.InvalidArgument)
	wantCode(t, link(sc, developerOf(sc.aman), keyOf(a), keyOf(b)), codes.PermissionDenied)
	wantCode(t, link(sc, mentorOf(sc.sana), keyOf(a), keyOf(b)), codes.NotFound)
	wantCode(t, link(sc, callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), keyOf(a), keyOf(b)), codes.PermissionDenied)

	// A chain a -> b -> c may not be closed into a loop.
	if err := link(sc, ctx, keyOf(a), keyOf(b)); err != nil {
		t.Fatal(err)
	}
	if err := link(sc, ctx, keyOf(b), keyOf(c)); err != nil {
		t.Fatal(err)
	}
	wantCode(t, link(sc, ctx, keyOf(b), keyOf(a)), codes.FailedPrecondition)
	wantCode(t, link(sc, ctx, keyOf(c), keyOf(a)), codes.FailedPrecondition)
	if err := link(sc, ctx, keyOf(a), keyOf(c)); err != nil {
		t.Fatalf("a shortcut that makes no loop is fine: %v", err)
	}

	archiveProject(t, sc)
	wantCode(t, link(sc, adminCtx(sc.admin), keyOf(c), keyOf(b)), codes.FailedPrecondition)
}

// ---- search ----

func TestSearchFindsTasksByWordsKeysAndDescriptions(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	token := "zq" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	mapTask := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = token + " draw the campus map" })
	newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = token + " fix the login" })
	pct := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = token + " growth 100% done" })
	newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = token + " growth 1000 done" })
	viaText := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.Title = "unrelated"
		r.Description = token + " needs the campus gate"
	})
	search := func(ctx context.Context, query, project string, limit int32) []string {
		t.Helper()
		resp, err := sc.srv.SearchTasks(ctx, &trackerpb.SearchTasksRequest{Query: query, Project: project, Limit: limit})
		if err != nil {
			t.Fatalf("search %q: %v", query, err)
		}
		var keys []string
		for _, task := range resp.GetTasks() {
			keys = append(keys, task.GetKey())
		}
		slices.Sort(keys)
		return keys
	}

	if got := search(mentorOf(sc.riya), token+" CAMPUS", sc.key, 0); !slices.Equal(got, sorted(keyOf(mapTask), keyOf(viaText))) {
		t.Fatalf("every word must match, in titles or descriptions, got %v", got)
	}
	if got := search(mentorOf(sc.riya), token+" 100%", sc.key, 0); !slices.Equal(got, []string{keyOf(pct)}) {
		t.Fatalf("a percent sign must match literally, got %v", got)
	}
	if got := search(developerOf(sc.aman), keyOf(mapTask), "", 0); !slices.Equal(got, []string{keyOf(mapTask)}) {
		t.Fatalf("a key should find its task, got %v", got)
	}
	if got := search(mentorOf(sc.riya), token, sc.key, 2); len(got) != 2 {
		t.Fatalf("the limit should cap the results at 2, got %v", got)
	}
	if got := search(adminCtx(sc.admin), token, "", 0); len(got) != 5 {
		t.Fatalf("an admin should find all five, got %v", got)
	}
	if got := search(mentorOf(sc.sana), token, "", 0); len(got) != 0 {
		t.Fatalf("someone outside the project must find nothing, got %v", got)
	}
}

func TestSearchPutsAnExactKeyFirstAndRejectsBadInput(t *testing.T) {
	sc := newScene(t)
	first := newTask(t, sc, nil)
	second := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "plain" })
	execSQL(t, sc, `update tasks set title = $2 where id = $1::uuid`, taskID(first), "mentions "+keyOf(second)+" in passing")

	resp, err := sc.srv.SearchTasks(mentorOf(sc.riya), &trackerpb.SearchTasksRequest{Query: keyOf(second), Project: sc.key})
	if err != nil || len(resp.GetTasks()) != 2 || resp.GetTasks()[0].GetKey() != keyOf(second) {
		t.Fatalf("the task whose key is the query should come first, got %v, %v", resp, err)
	}

	bad := map[string]*trackerpb.SearchTasksRequest{
		"no query":         {Query: "  "},
		"a long query":     {Query: strings.Repeat("x", 101)},
		"six words":        {Query: "a b c d e f"},
		"a negative limit": {Query: "x", Limit: -1},
	}
	for name, req := range bad {
		if _, err := sc.srv.SearchTasks(mentorOf(sc.riya), req); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	_, err = sc.srv.SearchTasks(mentorOf(sc.riya), &trackerpb.SearchTasksRequest{Query: "x", Project: newKey()})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.SearchTasks(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), &trackerpb.SearchTasksRequest{Query: "x"})
	wantCode(t, err, codes.PermissionDenied)
}
