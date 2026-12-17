package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	commonpb "tracker/gen/go/common"
	eventspb "tracker/gen/go/events"
	trackerpb "tracker/gen/go/tracker"
)

func ptr[T any](v T) *T { return &v }

func keyOf(task *trackerpb.Task) string { return task.GetSummary().GetKey() }

func mustUpdateTask(t *testing.T, sc scene, ctx context.Context, req *trackerpb.UpdateTaskRequest) *trackerpb.Task {
	t.Helper()
	got, err := sc.srv.UpdateTask(ctx, req)
	if err != nil {
		t.Fatalf("update task: %v", err)
	}
	return got
}

func dbState(t *testing.T, sc scene, id string) (state, previous string) {
	t.Helper()
	err := sc.db.outer.QueryRow(context.Background(),
		`select state, coalesce(previous_state, '') from tasks where id = $1::uuid`, id).Scan(&state, &previous)
	if err != nil {
		t.Fatal(err)
	}
	return state, previous
}

func eventsOfType(t *testing.T, sc scene, id, eventType string) []*eventspb.EventEnvelope {
	t.Helper()
	var out []*eventspb.EventEnvelope
	for _, row := range eventsAbout(t, sc.db, id) {
		if row.Type != eventType {
			continue
		}
		env := &eventspb.EventEnvelope{}
		if err := protojson.Unmarshal([]byte(row.Payload), env); err != nil {
			t.Fatalf("read stored event: %v", err)
		}
		out = append(out, env)
	}
	return out
}

func timelineCount(t *testing.T, sc scene, id, entryType string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = $2`, id, entryType)
}

// assign makes a member the task's assignee and puts the task in the given state (there is no handoff call yet).
func assign(t *testing.T, sc scene, id, memberID, state string) {
	t.Helper()
	execSQL(t, sc, `update tasks set assignee_id = $2::uuid, state = $3 where id = $1::uuid`, id, memberID, state)
}

func TestAMentorEditsEveryField(t *testing.T) {
	sc := newScene(t)
	milestone := mustMilestone(t, sc, "Beta", nil)
	bug := mustLabel(t, sc, "bug", "")
	task := newTask(t, sc, nil)

	got := mustUpdateTask(t, sc, mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{
		Task: keyOf(task), Title: ptr("  Draw the campus map "), Description: ptr("Why"),
		AcceptanceCriteria: ptr("1. It renders"), Priority: ptr(trackerpb.Priority_PRIORITY_URGENT),
		Type: ptr(trackerpb.TaskType_TASK_TYPE_BUG), ReviewerId: ptr(idOf(sc.riya)), MilestoneId: ptr(milestone.GetId()),
		LabelIds: &trackerpb.LabelIds{Ids: []string{bug.GetId()}}, DueDate: day(2027, 3, 14), Estimate: ptr(int32(5)),
	})

	s := got.GetSummary()
	if s.GetTitle() != "Draw the campus map" || s.GetPriority() != trackerpb.Priority_PRIORITY_URGENT ||
		s.GetType() != trackerpb.TaskType_TASK_TYPE_BUG || s.GetMilestoneId() != milestone.GetId() ||
		!isDay(s.GetDueDate(), 2027, 3, 14) || len(s.GetLabels()) != 1 || s.GetLabels()[0].GetName() != "bug" ||
		s.GetState() != trackerpb.TaskState_TASK_STATE_BACKLOG {
		t.Fatalf("unexpected summary %v", s)
	}
	if got.GetDescription() != "Why" || got.GetAcceptanceCriteria() != "1. It renders" || got.GetEstimate() != 5 ||
		got.GetReviewer().GetDisplayName() != "Riya" {
		t.Fatalf("unexpected task %v", got)
	}

	id := taskID(task)
	renamed := eventsOfType(t, sc, id, "task.renamed")
	if len(renamed) != 1 || renamed[0].GetTaskRenamed().GetTitle() != "Draw the campus map" ||
		renamed[0].GetTaskRenamed().GetKey() != keyOf(task) || renamed[0].GetCorrelationId() != "corr-test" {
		t.Fatalf("expected one task.renamed event with the new title, got %v", renamed)
	}
	if n := len(eventsOfType(t, sc, id, "task.state_changed")); n != 0 {
		t.Fatalf("no state change, so no task.state_changed event, got %d", n)
	}
	edits := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'edited'
		and data->'fields' @> '"title"'::jsonb and data->'fields' @> '"labels"'::jsonb`, id)
	if edits != 1 {
		t.Fatalf("expected one 'edited' timeline entry naming the changed fields, got %d", edits)
	}
}

func TestSendingTheCurrentValuesChangesNothing(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.Description = "Why"
		r.Priority = trackerpb.Priority_PRIORITY_HIGH
		r.Estimate = 3
	})
	id := taskID(task)

	got := mustUpdateTask(t, sc, mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{
		Task: id, Title: ptr(" Draw the map "), Description: ptr("Why"), Priority: ptr(trackerpb.Priority_PRIORITY_HIGH),
		Estimate: ptr(int32(3)), State: ptr(trackerpb.TaskState_TASK_STATE_BACKLOG),
	})
	mustUpdateTask(t, sc, mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{Task: id}) // nothing at all

	if got.GetSummary().GetTitle() != "Draw the map" {
		t.Fatalf("unexpected task %v", got)
	}
	if len(eventsOfType(t, sc, id, "task.renamed")) != 0 || timelineCount(t, sc, id, "edited") != 0 ||
		timelineCount(t, sc, id, "state_changed") != 0 {
		t.Fatal("unchanged values must not write events or timeline entries")
	}
}

func TestClearingOptionalFieldsAndReplacingLabels(t *testing.T) {
	sc := newScene(t)
	milestone := mustMilestone(t, sc, "Beta", nil)
	a, b, c := mustLabel(t, sc, "a", ""), mustLabel(t, sc, "b", ""), mustLabel(t, sc, "c", "")
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) {
		r.Description = "Why"
		r.ReviewerId = idOf(sc.riya)
		r.MilestoneId = milestone.GetId()
		r.DueDate = day(2027, 3, 14)
		r.Estimate = 5
		r.LabelIds = []string{a.GetId(), b.GetId()}
	})
	id := taskID(task)
	labelNames := func(got *trackerpb.Task) []string {
		var names []string
		for _, l := range got.GetSummary().GetLabels() {
			names = append(names, l.GetName())
		}
		return names
	}

	got := mustUpdateTask(t, sc, mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{
		Task: id, LabelIds: &trackerpb.LabelIds{Ids: []string{c.GetId(), c.GetId()}},
	})
	if !slices.Equal(labelNames(got), []string{"c"}) {
		t.Fatalf("the labels should be replaced as a whole set, got %v", labelNames(got))
	}

	got = mustUpdateTask(t, sc, mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{
		Task: id, Description: ptr(""), ReviewerId: ptr(""), MilestoneId: ptr(""), DueDate: &commonpb.Date{},
		Estimate: ptr(int32(0)), LabelIds: &trackerpb.LabelIds{},
	})
	if got.GetDescription() != "" || got.GetReviewer() != nil || got.GetSummary().GetMilestoneId() != "" ||
		got.GetSummary().GetDueDate() != nil || got.GetEstimate() != 0 || len(got.GetSummary().GetLabels()) != 0 ||
		got.GetSummary().GetTitle() != "Draw the map" {
		t.Fatalf("expected the optional fields to be cleared, got %v", got)
	}
}

func TestOnlyManagersEditFieldsButAnAssigneeMovesTheirOwnTask(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	assign(t, sc, id, idOf(sc.aman), "todo")
	inProgress := ptr(trackerpb.TaskState_TASK_STATE_IN_PROGRESS)

	_, err := sc.srv.UpdateTask(developerOf(sc.aman), &trackerpb.UpdateTaskRequest{Task: id, Title: ptr("Mine now")})
	wantCode(t, err, codes.PermissionDenied)
	_, err = sc.srv.UpdateTask(developerOf(sc.kiran), &trackerpb.UpdateTaskRequest{Task: id, State: inProgress})
	wantCode(t, err, codes.PermissionDenied) // a developer who is not the assignee
	if state, _ := dbState(t, sc, id); state != "todo" {
		t.Fatalf("nothing should have changed, got %s", state)
	}

	got := mustUpdateTask(t, sc, developerOf(sc.aman), &trackerpb.UpdateTaskRequest{
		Task: id, Title: ptr("Draw the map"), State: inProgress, // an unchanged title is not an edit
	})
	if got.GetSummary().GetState() != trackerpb.TaskState_TASK_STATE_IN_PROGRESS {
		t.Fatalf("the assignee should be able to start the task, got %v", got.GetSummary().GetState())
	}
	_, err = sc.srv.UpdateTask(developerOf(sc.aman), &trackerpb.UpdateTaskRequest{
		Task: id, State: ptr(trackerpb.TaskState_TASK_STATE_BLOCKED),
	})
	wantCode(t, err, codes.PermissionDenied) // only mentors and admins block

	if _, err := sc.srv.UpdateTask(adminCtx(sc.admin), &trackerpb.UpdateTaskRequest{Task: id, Title: ptr("By an admin")}); err != nil {
		t.Fatalf("an admin outside the project may edit: %v", err)
	}
}

func TestStateChangesAreRecordedAndBlockingRemembersTheOldState(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	assign(t, sc, id, idOf(sc.aman), "todo")
	move := func(ctx context.Context, to trackerpb.TaskState) error {
		_, err := sc.srv.UpdateTask(ctx, &trackerpb.UpdateTaskRequest{Task: id, State: &to})
		return err
	}

	if err := move(developerOf(sc.aman), trackerpb.TaskState_TASK_STATE_IN_PROGRESS); err != nil {
		t.Fatal(err)
	}
	changed := eventsOfType(t, sc, id, "task.state_changed")
	if len(changed) != 1 || changed[0].GetCorrelationId() != "corr-test" {
		t.Fatalf("expected one task.state_changed event, got %v", changed)
	}
	if p := changed[0].GetTaskStateChanged(); p.GetFromState() != "todo" || p.GetToState() != "in_progress" ||
		p.GetActorId() != idOf(sc.aman) || p.GetKey() != keyOf(task) || p.GetProjectId() == "" {
		t.Fatalf("unexpected event payload %v", p)
	}
	if timelineCount(t, sc, id, "state_changed") != 1 {
		t.Fatal("expected one 'state_changed' timeline entry")
	}

	if err := move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_BLOCKED); err != nil {
		t.Fatal(err)
	}
	if state, previous := dbState(t, sc, id); state != "blocked" || previous != "in_progress" {
		t.Fatalf("expected blocked, remembering in_progress, got %s and %q", state, previous)
	}
	wantCode(t, move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_TODO), codes.FailedPrecondition)
	wantCode(t, move(developerOf(sc.aman), trackerpb.TaskState_TASK_STATE_IN_PROGRESS), codes.PermissionDenied)
	if err := move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_IN_PROGRESS); err != nil {
		t.Fatal(err)
	}
	if state, previous := dbState(t, sc, id); state != "in_progress" || previous != "" {
		t.Fatalf("expected in_progress with nothing remembered, got %s and %q", state, previous)
	}

	wantCode(t, move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_IN_REVIEW), codes.InvalidArgument)
	wantCode(t, move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_DONE), codes.InvalidArgument)
	wantCode(t, move(mentorOf(sc.riya), trackerpb.TaskState_TASK_STATE_TODO), codes.FailedPrecondition)
	if len(eventsOfType(t, sc, id, "task.state_changed")) != 3 {
		t.Fatal("only the three real moves should have produced events")
	}
}

func TestRefusedUpdatesLeaveNothingBehind(t *testing.T) {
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
	task := newTask(t, sc, nil)
	id := taskID(task)

	cases := map[string]*trackerpb.UpdateTaskRequest{
		"an empty title":                 {Title: ptr("  ")},
		"a title too long":               {Title: ptr(strings.Repeat("x", 201))},
		"an unknown state":               {State: ptr(trackerpb.TaskState_TASK_STATE_UNSPECIFIED)},
		"an unknown priority":            {Priority: ptr(trackerpb.Priority_PRIORITY_UNSPECIFIED)},
		"an unknown type":                {Type: ptr(trackerpb.TaskType_TASK_TYPE_UNSPECIFIED)},
		"a negative estimate":            {Estimate: ptr(int32(-1))},
		"a date that does not exist":     {DueDate: day(2027, 2, 30)},
		"a reviewer that is no id":       {ReviewerId: ptr("riya")},
		"a reviewer who is a developer":  {ReviewerId: ptr(idOf(sc.aman))},
		"a reviewer from outside":        {ReviewerId: ptr(idOf(sc.sana))},
		"a milestone of another project": {MilestoneId: ptr(theirMilestone.GetId())},
		"a label that is no id":          {LabelIds: &trackerpb.LabelIds{Ids: []string{"bug"}}},
		"a label of another project":     {LabelIds: &trackerpb.LabelIds{Ids: []string{theirLabel.GetId()}}},
		"moving to In Review":            {State: ptr(trackerpb.TaskState_TASK_STATE_IN_REVIEW)},
		"moving to Done":                 {State: ptr(trackerpb.TaskState_TASK_STATE_DONE)},
	}
	for name, req := range cases {
		req.Task = id
		// A valid edit rides along, to prove a refused request is refused as a whole.
		req.Description = ptr("should not be saved")
		if _, err := sc.srv.UpdateTask(mentorOf(sc.riya), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
	}
	got, err := getTask(sc, mentorOf(sc.riya), id)
	if err != nil || got.GetDescription() != "" || got.GetSummary().GetTitle() != "Draw the map" {
		t.Fatalf("nothing may have changed, got %v, %v", got, err)
	}
	if len(eventsOfType(t, sc, id, "task.renamed")) != 0 || timelineCount(t, sc, id, "edited") != 0 {
		t.Fatal("refused updates must not leave events or timeline entries")
	}
}

func TestWhoMayUpdateATask(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	req := func(title string) *trackerpb.UpdateTaskRequest {
		return &trackerpb.UpdateTaskRequest{Task: keyOf(task), Title: ptr(title)}
	}

	_, err := sc.srv.UpdateTask(mentorOf(sc.sana), req("Hijacked"))
	wantCode(t, err, codes.NotFound) // a mentor of another project cannot even see it
	_, err = sc.srv.UpdateTask(callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), req("Read only"))
	wantCode(t, err, codes.PermissionDenied)
	_, err = sc.srv.UpdateTask(mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{Task: sc.key + "-99", Title: ptr("x")})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.UpdateTask(mentorOf(sc.riya), &trackerpb.UpdateTaskRequest{Task: "hello", Title: ptr("x")})
	wantCode(t, err, codes.InvalidArgument)
	if _, err := sc.srv.UpdateTask(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), req("With a token")); err != nil {
		t.Fatalf("a token with tasks:write may update: %v", err)
	}

	archiveProject(t, sc)
	_, err = sc.srv.UpdateTask(adminCtx(sc.admin), req("Too late"))
	wantCode(t, err, codes.FailedPrecondition)
	got, err := getTask(sc, adminCtx(sc.admin), taskID(task))
	if err != nil || got.GetSummary().GetTitle() != "With a token" {
		t.Fatalf("an archived project's tasks stay as they were, got %v, %v", got, err)
	}
}
