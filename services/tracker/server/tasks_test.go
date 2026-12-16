package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

const feature = trackerpb.TaskType_TASK_TYPE_FEATURE

// ---- helpers ----

func execSQL(t *testing.T, sc scene, sql string, args ...any) {
	t.Helper()
	if _, err := sc.db.outer.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func countRows(t *testing.T, sc scene, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := sc.db.outer.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func tasksIn(t *testing.T, sc scene, key string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from tasks t join projects p on p.id = t.project_id where p.key = $1`, key)
}

// newTask creates a task as Riya, the project's lead. change may adjust the request.
func newTask(t *testing.T, sc scene, change func(*trackerpb.CreateTaskRequest)) *trackerpb.Task {
	t.Helper()
	req := &trackerpb.CreateTaskRequest{Project: sc.key, Title: "Draw the map", Type: feature}
	if change != nil {
		change(req)
	}
	task, err := sc.srv.CreateTask(mentorOf(sc.riya), req)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return task
}

func getTask(sc scene, ctx context.Context, ref string) (*trackerpb.Task, error) {
	return sc.srv.GetTask(ctx, &trackerpb.GetTaskRequest{Task: ref})
}

func listTasks(t *testing.T, sc scene, ctx context.Context, req *trackerpb.ListTasksRequest) *trackerpb.ListTasksResponse {
	t.Helper()
	resp, err := sc.srv.ListTasks(ctx, req)
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	return resp
}

func taskIDs(resp *trackerpb.ListTasksResponse) []string {
	var ids []string
	for _, task := range resp.GetTasks() {
		ids = append(ids, task.GetId())
	}
	slices.Sort(ids)
	return ids
}

func sorted(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

func taskID(task *trackerpb.Task) string { return task.GetSummary().GetId() }

// ---- CreateTask ----

func TestAMentorCreatesATaskWithEverythingAttached(t *testing.T) {
	sc := newScene(t)
	milestone := mustMilestone(t, sc, "Beta", nil)
	bug := mustLabel(t, sc, "bug", "#FF0000")
	ui := mustLabel(t, sc, "ui", "")

	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.Title = "  Draw the map "
		r.Description = "Why we need it"
		r.AcceptanceCriteria = "1. It renders"
		r.Type = trackerpb.TaskType_TASK_TYPE_BUG
		r.Priority = trackerpb.Priority_PRIORITY_HIGH
		r.ReviewerId = idOf(sc.riya)
		r.MilestoneId = milestone.GetId()
		r.LabelIds = []string{ui.GetId(), bug.GetId()}
		r.DueDate = day(2027, 3, 14)
		r.Estimate = 5
	})

	s := task.GetSummary()
	if s.GetKey() != sc.key+"-1" || s.GetTitle() != "Draw the map" || s.GetState() != trackerpb.TaskState_TASK_STATE_BACKLOG ||
		s.GetPriority() != trackerpb.Priority_PRIORITY_HIGH || s.GetType() != trackerpb.TaskType_TASK_TYPE_BUG ||
		s.GetAssignee() != nil || s.GetMilestoneId() != milestone.GetId() || !isDay(s.GetDueDate(), 2027, 3, 14) ||
		s.GetHasOpenBlockers() {
		t.Fatalf("unexpected summary %v", s)
	}
	if task.GetDescription() != "Why we need it" || task.GetAcceptanceCriteria() != "1. It renders" || task.GetEstimate() != 5 ||
		task.GetReviewer().GetDisplayName() != "Riya" || task.GetCreator().GetId() != idOf(sc.riya) {
		t.Fatalf("unexpected task %v", task)
	}
	labels := s.GetLabels()
	if len(labels) != 2 || labels[0].GetName() != "bug" || labels[0].GetColor() != "#ff0000" || labels[1].GetName() != "ui" {
		t.Fatalf("expected the labels bug and ui, got %v", labels)
	}

	evs := eventsAbout(t, sc.db, s.GetId())
	if len(evs) != 1 || evs[0].Type != "task.created" || evs[0].CorrelationID != "corr-test" {
		t.Fatalf("expected one task.created event with the correlation id, got %+v", evs)
	}
	env := &eventspb.EventEnvelope{}
	if err := protojson.Unmarshal([]byte(evs[0].Payload), env); err != nil {
		t.Fatal(err)
	}
	created := env.GetTaskCreated()
	if created.GetKey() != s.GetKey() || created.GetCreatorId() != idOf(sc.riya) ||
		created.GetType() != "bug" || created.GetPriority() != "high" {
		t.Fatalf("unexpected event payload %v", created)
	}
	n := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'created' and actor_id = $2::uuid`,
		s.GetId(), idOf(sc.riya))
	if n != 1 {
		t.Fatalf("expected one 'created' timeline entry by Riya, got %d", n)
	}
}

func TestANewTaskStartsInBacklogWithMediumPriority(t *testing.T) {
	sc := newScene(t)

	task := newTask(t, sc, nil)

	s := task.GetSummary()
	if s.GetState() != trackerpb.TaskState_TASK_STATE_BACKLOG || s.GetPriority() != trackerpb.Priority_PRIORITY_MEDIUM ||
		s.GetAssignee() != nil || task.GetReviewer() != nil || s.GetDueDate() != nil {
		t.Fatalf("unexpected defaults %v", task)
	}
}

func TestTaskNumbersCountUpAndARefusedTaskDoesNotUseOne(t *testing.T) {
	sc := newScene(t)
	other := otherProject(t, sc)

	first := newTask(t, sc, nil)
	_, err := sc.srv.CreateTask(mentorOf(sc.riya), &trackerpb.CreateTaskRequest{
		Project: sc.key, Title: "Refused", Type: feature, ReviewerId: idOf(sc.aman), // Aman is not a mentor here
	})
	wantCode(t, err, codes.InvalidArgument)
	second := newTask(t, sc, nil)
	third, err := sc.srv.CreateTask(mentorOf(sc.sana), &trackerpb.CreateTaskRequest{Project: other, Title: "Elsewhere", Type: feature})
	if err != nil {
		t.Fatal(err)
	}

	if first.GetSummary().GetKey() != sc.key+"-1" || second.GetSummary().GetKey() != sc.key+"-2" ||
		third.GetSummary().GetKey() != other+"-1" {
		t.Fatalf("expected -1 and -2 (no gap) and a separate count per project, got %s, %s and %s",
			first.GetSummary().GetKey(), second.GetSummary().GetKey(), third.GetSummary().GetKey())
	}
}

func TestInvalidTasksAreRefusedAndLeaveNothingBehind(t *testing.T) {
	sc := newScene(t)
	other := otherProject(t, sc)
	theirMilestone, err := sc.srv.CreateMilestone(mentorOf(sc.sana), &trackerpb.CreateMilestoneRequest{Project: other, Name: "Theirs"})
	if err != nil {
		t.Fatal(err)
	}
	theirLabel, err := sc.srv.CreateLabel(mentorOf(sc.sana), &trackerpb.CreateLabelRequest{Project: other, Name: "theirs"})
	if err != nil {
		t.Fatal(err)
	}
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	missing := "00000000-0000-4000-8000-000000000001"

	cases := map[string]func(*trackerpb.CreateTaskRequest){
		"no title":                       func(r *trackerpb.CreateTaskRequest) { r.Title = "  " },
		"a title too long":               func(r *trackerpb.CreateTaskRequest) { r.Title = strings.Repeat("x", 201) },
		"no type":                        func(r *trackerpb.CreateTaskRequest) { r.Type = trackerpb.TaskType_TASK_TYPE_UNSPECIFIED },
		"a negative estimate":            func(r *trackerpb.CreateTaskRequest) { r.Estimate = -1 },
		"a date that does not exist":     func(r *trackerpb.CreateTaskRequest) { r.DueDate = day(2027, 2, 30) },
		"a reviewer that is no id":       func(r *trackerpb.CreateTaskRequest) { r.ReviewerId = "riya" },
		"a milestone that is no id":      func(r *trackerpb.CreateTaskRequest) { r.MilestoneId = "beta" },
		"a label that is no id":          func(r *trackerpb.CreateTaskRequest) { r.LabelIds = []string{"bug"} },
		"a reviewer who is a developer":  func(r *trackerpb.CreateTaskRequest) { r.ReviewerId = idOf(sc.aman) },
		"a reviewer from outside":        func(r *trackerpb.CreateTaskRequest) { r.ReviewerId = idOf(sc.sana) },
		"a milestone that is missing":    func(r *trackerpb.CreateTaskRequest) { r.MilestoneId = missing },
		"a milestone of another project": func(r *trackerpb.CreateTaskRequest) { r.MilestoneId = theirMilestone.GetId() },
		"a label that is missing":        func(r *trackerpb.CreateTaskRequest) { r.LabelIds = []string{missing} },
		"a label of another project":     func(r *trackerpb.CreateTaskRequest) { r.LabelIds = []string{theirLabel.GetId()} },
	}
	for name, change := range cases {
		req := &trackerpb.CreateTaskRequest{Project: sc.key, Title: "Draw the map", Type: feature}
		change(req)
		if _, err := sc.srv.CreateTask(mentorOf(sc.riya), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
	}
	if n := tasksIn(t, sc, sc.key); n != 0 {
		t.Fatalf("no refused task may be saved, got %d", n)
	}
	if evs := eventsAbout(t, sc.db, sc.key+"-"); len(evs) != 0 {
		t.Fatalf("no refused task may leave an event, got %+v", evs)
	}
}

func TestWhoMayCreateTasks(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	req := func(title string) *trackerpb.CreateTaskRequest {
		return &trackerpb.CreateTaskRequest{Project: sc.key, Title: title, Type: feature}
	}

	refused := map[string]struct {
		ctx  context.Context
		code codes.Code
	}{
		"a developer of the project":    {developerOf(sc.aman), codes.PermissionDenied},
		"a mentor of another project":   {mentorOf(sc.sana), codes.NotFound},
		"a token limited to tasks:read": {callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), codes.PermissionDenied},
	}
	for who, c := range refused {
		if _, err := sc.srv.CreateTask(c.ctx, req("refused")); status.Code(err) != c.code {
			t.Errorf("%s: expected %v, got %v", who, c.code, err)
		}
	}
	if n := tasksIn(t, sc, sc.key); n != 0 {
		t.Fatalf("nothing should be saved so far, got %d tasks", n)
	}

	if _, err := sc.srv.CreateTask(adminCtx(sc.admin), req("by an admin")); err != nil {
		t.Fatalf("an admin outside the project may create tasks: %v", err)
	}
	if _, err := sc.srv.CreateTask(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), req("by a token")); err != nil {
		t.Fatalf("a token with tasks:write may create tasks: %v", err)
	}
	archiveProject(t, sc)
	_, err := sc.srv.CreateTask(adminCtx(sc.admin), req("too late"))
	wantCode(t, err, codes.FailedPrecondition)
	if n := tasksIn(t, sc, sc.key); n != 2 {
		t.Fatalf("expected exactly the two allowed tasks, got %d", n)
	}
}

// ---- GetTask ----

func TestMembersReadTasksByKeyOrIdAndOutsidersCannot(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.ReviewerId = idOf(sc.riya) })
	id, key := taskID(task), task.GetSummary().GetKey()

	readers := map[string]context.Context{"a developer": developerOf(sc.aman), "an admin": adminCtx(sc.admin)}
	for _, ref := range []string{key, strings.ToLower(key), "  " + key + " ", id} {
		for who, ctx := range readers {
			got, err := getTask(sc, ctx, ref)
			if err != nil || taskID(got) != id || got.GetReviewer().GetDisplayName() != "Riya" {
				t.Errorf("%s reading %q: got %v, %v", who, ref, got, err)
			}
		}
	}

	_, errOutsider := getTask(sc, mentorOf(sc.sana), key)
	_, errMissing := getTask(sc, adminCtx(sc.admin), sc.key+"-99")
	wantCode(t, errOutsider, codes.NotFound)
	wantCode(t, errMissing, codes.NotFound)
	if status.Convert(errOutsider).Message() != status.Convert(errMissing).Message() {
		t.Fatal("a task you cannot see must look exactly like one that does not exist")
	}

	_, err := getTask(sc, adminCtx(sc.admin), "hello")
	wantCode(t, err, codes.InvalidArgument)
	_, err = getTask(sc, adminCtx(sc.admin), "  ")
	wantCode(t, err, codes.InvalidArgument)
	_, err = getTask(sc, callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), key)
	wantCode(t, err, codes.PermissionDenied)
	if _, err := getTask(sc, callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), key); err != nil {
		t.Fatalf("a token with tasks:read may read: %v", err)
	}
}

func TestGetTaskShowsTheChecklistAndDependencies(t *testing.T) {
	sc := newScene(t)
	blocker := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "Blocker" })
	waiting := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "Waiting" })
	execSQL(t, sc, `insert into task_dependencies (blocker_id, blocked_id) values ($1::uuid, $2::uuid)`, taskID(blocker), taskID(waiting))
	execSQL(t, sc, `insert into subtasks (id, task_id, text, done, position) values (gen_random_uuid(), $1::uuid, 'second', true, 2)`, taskID(blocker))
	execSQL(t, sc, `insert into subtasks (id, task_id, text, done, position) values (gen_random_uuid(), $1::uuid, 'first', false, 1)`, taskID(blocker))
	ctx := mentorOf(sc.riya)

	gotWaiting, err := getTask(sc, ctx, taskID(waiting))
	if err != nil {
		t.Fatal(err)
	}
	if len(gotWaiting.GetBlockedBy()) != 1 || gotWaiting.GetBlockedBy()[0].GetKey() != blocker.GetSummary().GetKey() ||
		gotWaiting.GetBlockedBy()[0].GetState() != trackerpb.TaskState_TASK_STATE_BACKLOG ||
		!gotWaiting.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("the waiting task should be blocked by the first, got %v", gotWaiting)
	}
	gotBlocker, err := getTask(sc, ctx, taskID(blocker))
	if err != nil {
		t.Fatal(err)
	}
	subtasks := gotBlocker.GetSubtasks()
	if len(gotBlocker.GetBlocks()) != 1 || gotBlocker.GetBlocks()[0].GetKey() != waiting.GetSummary().GetKey() ||
		gotBlocker.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("the blocker should block the waiting task and have no blockers itself, got %v", gotBlocker)
	}
	if len(subtasks) != 2 || subtasks[0].GetText() != "first" || subtasks[0].GetDone() ||
		subtasks[1].GetText() != "second" || !subtasks[1].GetDone() {
		t.Fatalf("expected the checklist in order, got %v", subtasks)
	}

	execSQL(t, sc, `update tasks set state = 'done' where id = $1::uuid`, taskID(blocker))
	gotWaiting, err = getTask(sc, ctx, taskID(waiting))
	if err != nil || gotWaiting.GetSummary().GetHasOpenBlockers() {
		t.Fatalf("a finished blocker is no longer open, got %v, %v", gotWaiting, err)
	}
}

// ---- ListTasks ----

func TestListTasksFiltersAndPages(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	label := mustLabel(t, sc, "bug", "")
	milestone := mustMilestone(t, sc, "Beta", nil)
	urgent := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.Title = "urgent"
		r.Priority = trackerpb.Priority_PRIORITY_URGENT
		r.LabelIds = []string{label.GetId()}
	})
	inProgress := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "in progress"; r.MilestoneId = milestone.GetId() })
	done := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "done"; r.DueDate = day(2027, 1, 10) })
	reviewed := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "reviewed"; r.ReviewerId = idOf(sc.riya) })
	plain := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.Title = "plain" })
	execSQL(t, sc, `update tasks set state = 'in_progress', assignee_id = $2::uuid where id = $1::uuid`, taskID(inProgress), idOf(sc.aman))
	execSQL(t, sc, `update tasks set state = 'done' where id = $1::uuid`, taskID(done))
	admin := adminCtx(sc.admin)

	cases := []struct {
		name string
		ctx  context.Context
		req  *trackerpb.ListTasksRequest
		want []string
	}{
		{"every task of the project", admin, &trackerpb.ListTasksRequest{},
			sorted(taskID(urgent), taskID(inProgress), taskID(done), taskID(reviewed), taskID(plain))},
		{"by one state", admin, &trackerpb.ListTasksRequest{States: []trackerpb.TaskState{trackerpb.TaskState_TASK_STATE_IN_PROGRESS}},
			sorted(taskID(inProgress))},
		{"by two states", admin, &trackerpb.ListTasksRequest{States: []trackerpb.TaskState{
			trackerpb.TaskState_TASK_STATE_IN_PROGRESS, trackerpb.TaskState_TASK_STATE_DONE}},
			sorted(taskID(inProgress), taskID(done))},
		{"by priority", admin, &trackerpb.ListTasksRequest{Priorities: []trackerpb.Priority{trackerpb.Priority_PRIORITY_URGENT}},
			sorted(taskID(urgent))},
		{"by assignee", admin, &trackerpb.ListTasksRequest{AssigneeId: idOf(sc.aman)}, sorted(taskID(inProgress))},
		{"assigned to me", developerOf(sc.aman), &trackerpb.ListTasksRequest{AssignedToMe: true}, sorted(taskID(inProgress))},
		{"by label", admin, &trackerpb.ListTasksRequest{LabelIds: []string{label.GetId()}}, sorted(taskID(urgent))},
		{"by milestone", admin, &trackerpb.ListTasksRequest{MilestoneId: milestone.GetId()}, sorted(taskID(inProgress))},
		{"by reviewer", admin, &trackerpb.ListTasksRequest{ReviewerId: idOf(sc.riya)}, sorted(taskID(reviewed))},
		{"due before a date", admin, &trackerpb.ListTasksRequest{DueBefore: day(2027, 2, 1)}, sorted(taskID(done))},
		{"nothing matches", admin, &trackerpb.ListTasksRequest{States: []trackerpb.TaskState{trackerpb.TaskState_TASK_STATE_BLOCKED}}, nil},
	}
	for _, tc := range cases {
		tc.req.Project, tc.req.PageSize = sc.key, 100
		if got := taskIDs(listTasks(t, sc, tc.ctx, tc.req)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: expected %v, got %v", tc.name, tc.want, got)
		}
	}

	// Paging: pages of two cover five tasks exactly once.
	var got []string
	token, pages := "", 0
	for {
		resp := listTasks(t, sc, admin, &trackerpb.ListTasksRequest{Project: sc.key, PageSize: 2, PageToken: token})
		pages++
		if len(resp.GetTasks()) > 2 {
			t.Fatalf("a page may hold at most 2 tasks, got %d", len(resp.GetTasks()))
		}
		for _, task := range resp.GetTasks() {
			got = append(got, task.GetId())
		}
		token = resp.GetNextPageToken()
		if token == "" || pages > 10 {
			break
		}
	}
	slices.Sort(got)
	want := sorted(taskID(urgent), taskID(inProgress), taskID(done), taskID(reviewed), taskID(plain))
	if pages != 3 || !slices.Equal(got, want) {
		t.Fatalf("expected 3 pages covering each task exactly once, got %d pages and %v", pages, got)
	}
}

func TestListTasksOnlyShowsWhatTheCallerMaySee(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mine := newTask(t, sc, nil)
	other := otherProject(t, sc)
	theirs, err := sc.srv.CreateTask(mentorOf(sc.sana), &trackerpb.CreateTaskRequest{Project: other, Title: "Theirs", Type: feature})
	if err != nil {
		t.Fatal(err)
	}
	everything := func() *trackerpb.ListTasksRequest { return &trackerpb.ListTasksRequest{PageSize: 100} }

	if got := taskIDs(listTasks(t, sc, developerOf(sc.aman), everything())); !slices.Equal(got, sorted(taskID(mine))) {
		t.Fatalf("a developer should see only their own project's tasks, got %v", got)
	}
	if got := taskIDs(listTasks(t, sc, mentorOf(sc.sana), everything())); !slices.Equal(got, sorted(taskID(theirs))) {
		t.Fatalf("Sana should see only her project's tasks, got %v", got)
	}
	all := taskIDs(listTasks(t, sc, adminCtx(sc.admin), everything()))
	if !slices.Contains(all, taskID(mine)) || !slices.Contains(all, taskID(theirs)) {
		t.Fatal("an admin should see the tasks of every project")
	}

	_, err = sc.srv.ListTasks(developerOf(sc.aman), &trackerpb.ListTasksRequest{Project: other})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.ListTasks(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), everything())
	wantCode(t, err, codes.PermissionDenied)
}

func TestListTasksRejectsBadInput(t *testing.T) {
	sc := newScene(t)
	cases := map[string]*trackerpb.ListTasksRequest{
		"an unspecified state":           {States: []trackerpb.TaskState{trackerpb.TaskState_TASK_STATE_UNSPECIFIED}},
		"an unknown priority":            {Priorities: []trackerpb.Priority{trackerpb.Priority(99)}},
		"an assignee that is no id":      {AssigneeId: "aman"},
		"someone else's tasks and mine":  {AssigneeId: idOf(sc.aman), AssignedToMe: true},
		"a milestone that is no id":      {MilestoneId: "beta"},
		"a label that is no id":          {LabelIds: []string{"bug"}},
		"a due date that does not exist": {DueBefore: day(2027, 2, 30)},
		"a negative page size":           {PageSize: -1},
		"a page token that is garbage":   {PageToken: "not a token"},
	}
	for name, req := range cases {
		if _, err := sc.srv.ListTasks(adminCtx(sc.admin), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
	}
}

// ---- how tasks relate to milestones and labels ----

func TestMilestoneCountsAndLabelDeletionFollowTheirTasks(t *testing.T) {
	sc := newScene(t)
	milestone := mustMilestone(t, sc, "Beta", nil)
	label := mustLabel(t, sc, "bug", "")
	finished := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.MilestoneId = milestone.GetId()
		r.LabelIds = []string{label.GetId()}
	})
	dropped := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.MilestoneId = milestone.GetId() })
	execSQL(t, sc, `update tasks set state = 'done' where id = $1::uuid`, taskID(finished))
	execSQL(t, sc, `update tasks set state = 'cancelled' where id = $1::uuid`, taskID(dropped))

	resp, err := sc.srv.ListMilestones(mentorOf(sc.riya), &trackerpb.ListMilestonesRequest{Project: sc.key})
	if err != nil || len(resp.GetMilestones()) != 1 ||
		resp.GetMilestones()[0].GetTotalTasks() != 1 || resp.GetMilestones()[0].GetDoneTasks() != 1 {
		t.Fatalf("expected 1 task of which 1 done (the cancelled one left out), got %v, %v", resp, err)
	}

	if _, err := sc.srv.DeleteLabel(mentorOf(sc.riya), &trackerpb.DeleteLabelRequest{Id: label.GetId()}); err != nil {
		t.Fatal(err)
	}
	got, err := getTask(sc, mentorOf(sc.riya), taskID(finished))
	if err != nil || len(got.GetSummary().GetLabels()) != 0 {
		t.Fatalf("deleting a label should take it off its tasks, got %v, %v", got, err)
	}
}

func TestTaskCallsNeedNoIdentity(t *testing.T) {
	sc := newScene(t)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	task := newTask(t, sc, nil) // creating a task needs nothing from Identity

	sc.srv.members = fakeMembers{known: map[string]*identitypb.MemberSummary{}} // nothing cached either
	got, err := getTask(sc, mentorOf(sc.riya), taskID(task))
	if err != nil {
		t.Fatalf("reading a task must not fail because names cannot be found: %v", err)
	}
	if got.GetCreator().GetId() != idOf(sc.riya) || got.GetCreator().GetDisplayName() != "" {
		t.Fatalf("expected the creator's id without a name, got %v", got.GetCreator())
	}
}
