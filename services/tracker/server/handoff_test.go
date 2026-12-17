package server

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

func handoffTo(sc scene, ctx context.Context, task string, to *identitypb.Member, note string) (*trackerpb.HandoffResult, error) {
	return sc.srv.Handoff(ctx, &trackerpb.HandoffRequest{Task: task, ToMemberId: idOf(to), Note: note})
}

func handoffRows(t *testing.T, sc scene, id string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from handoffs where task_id = $1::uuid`, id)
}

func botOf(name string, roles ...identitypb.Role) *identitypb.Member {
	b := person(name, roles...)
	b.Summary.Kind = identitypb.MemberKind_MEMBER_KIND_BOT
	return b
}

func TestAMentorHandsABacklogTaskToADeveloper(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	note := "Start with the tiles " + id[:8]

	res, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, "  "+note+"  ")
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	summary := res.GetTask().GetSummary()
	if summary.GetState() != trackerpb.TaskState_TASK_STATE_TODO || summary.GetAssignee().GetDisplayName() != "Aman" {
		t.Fatalf("expected Aman and Todo, got %v", summary)
	}
	h := res.GetHandoff()
	if h.GetId() == "" || h.GetNote() != note || h.GetFromMember().GetDisplayName() != "Riya" ||
		h.GetToMember().GetId() != idOf(sc.aman) || h.GetCreatedAt() == nil {
		t.Fatalf("unexpected handoff %v", h)
	}

	if n := handoffRows(t, sc, id); n != 1 {
		t.Fatalf("expected 1 handoff row, got %d", n)
	}
	if n := timelineCount(t, sc, id, "handoff"); n != 1 {
		t.Fatalf("expected 1 handoff timeline entry, got %d", n)
	}
	if n := timelineCount(t, sc, id, "state_changed"); n != 1 {
		t.Fatalf("expected 1 state_changed entry, got %d", n)
	}
	onTimeline := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'handoff' and data->>'note' = $2`, id, note)
	if onTimeline != 1 {
		t.Fatal("the note belongs on the timeline entry")
	}

	handed := eventsOfType(t, sc, id, "task.handed_off")
	if len(handed) != 1 {
		t.Fatalf("expected 1 task.handed_off event, got %d", len(handed))
	}
	p := handed[0].GetTaskHandedOff()
	if p.GetHandoffId() != h.GetId() || p.GetFromMemberId() != idOf(sc.riya) || p.GetToMemberId() != idOf(sc.aman) || p.GetKey() != keyOf(task) {
		t.Fatalf("unexpected event %v", p)
	}
	moved := eventsOfType(t, sc, id, "task.state_changed")
	if len(moved) != 1 || moved[0].GetTaskStateChanged().GetFromState() != "backlog" || moved[0].GetTaskStateChanged().GetToState() != "todo" {
		t.Fatalf("expected one backlog to todo event, got %v", moved)
	}
	if leaked := eventsAbout(t, sc.db, note); len(leaked) != 0 {
		t.Fatal("the handoff note must never appear in an event")
	}
}

func TestAHandoffOfAStartedTaskKeepsItsStateAndEveryHandoffIsKept(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	assign(t, sc, id, idOf(sc.kiran), "in_progress")

	first, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, "")
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if s := first.GetTask().GetSummary(); s.GetState() != trackerpb.TaskState_TASK_STATE_IN_PROGRESS || s.GetAssignee().GetId() != idOf(sc.aman) {
		t.Fatalf("a started task keeps its state, got %v", s)
	}
	if _, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.kiran, "Over to you again"); err != nil {
		t.Fatalf("second handoff: %v", err)
	}

	if n := handoffRows(t, sc, id); n != 2 {
		t.Fatalf("every handoff is kept, expected 2 rows, got %d", n)
	}
	if n := len(eventsOfType(t, sc, id, "task.handed_off")); n != 2 {
		t.Fatalf("expected 2 task.handed_off events, got %d", n)
	}
	if n := len(eventsOfType(t, sc, id, "task.state_changed")); n != 0 {
		t.Fatalf("no state changed, so no task.state_changed event, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from handoffs where task_id = $1::uuid and note is null`, id); n != 1 {
		t.Fatalf("expected one handoff without a note, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'handoff' and data ? 'note'`, id); n != 1 {
		t.Fatalf("expected the note on one timeline entry only, got %d", n)
	}
}

func TestOnlyMentorsAndAdminsHandOffAndOnlyWithWriteAccess(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)

	refused := map[string]struct {
		ctx  context.Context
		code codes.Code
	}{
		"a developer":                 {developerOf(sc.aman), codes.PermissionDenied},
		"a mentor of another project": {mentorOf(sc.sana), codes.NotFound},
		"a read-only token":           {callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), codes.PermissionDenied},
		"nobody logged in":            {context.Background(), codes.Unauthenticated},
	}
	for name, c := range refused {
		_, err := handoffTo(sc, c.ctx, keyOf(task), sc.aman, "")
		if got := status.Code(err); got != c.code {
			t.Errorf("%s: expected %v, got %v (%v)", name, c.code, got, err)
		}
	}
	if n := handoffRows(t, sc, id); n != 0 {
		t.Fatalf("refused handoffs must leave nothing behind, found %d rows", n)
	}

	if _, err := handoffTo(sc, adminCtx(sc.admin), keyOf(task), sc.aman, ""); err != nil {
		t.Fatalf("an admin may hand off: %v", err)
	}
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	if _, err := handoffTo(sc, writeOnly, keyOf(task), sc.kiran, ""); err != nil {
		t.Fatalf("a tasks:write token may hand off: %v", err)
	}
	if n := handoffRows(t, sc, id); n != 2 {
		t.Fatalf("expected 2 rows, got %d", n)
	}
}

func TestAHandoffGoesOnlyToAnActiveHumanDeveloperOfTheProject(t *testing.T) {
	helper := botOf("Helper bot")
	gone := person("Gone", identitypb.Role_ROLE_DEVELOPER)
	gone.Summary.Active = false
	stranger := person("Stranger", identitypb.Role_ROLE_DEVELOPER) // Identity knows nobody by this id here
	sc := newScene(t, helper, gone)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.sana, asMentor)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	for _, p := range []*identitypb.Member{helper, gone} { // rows that AddProjectMember would have refused
		execSQL(t, sc, `insert into project_members (project_id, member_id, role) select id, $2::uuid, 'developer' from projects where key = $1`, sc.key, idOf(p))
	}
	task := newTask(t, sc, nil)
	id := taskID(task)

	targets := map[string]*identitypb.Member{
		"a mentor who is not a developer": sc.sana,
		"a developer outside the project": sc.kiran,
		"a bot":                           helper,
		"a deactivated member":            gone,
		"somebody nobody knows":           stranger,
	}
	for name, target := range targets {
		_, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), target, "")
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v (%v)", name, got, err)
		}
	}
	_, err := sc.srv.Handoff(mentorOf(sc.riya), &trackerpb.HandoffRequest{Task: keyOf(task), ToMemberId: "nope"})
	wantCode(t, err, codes.InvalidArgument)
	if n := handoffRows(t, sc, id); n != 0 {
		t.Fatalf("refused handoffs must leave nothing behind, found %d rows", n)
	}

	for _, closed := range []string{"done", "cancelled"} {
		execSQL(t, sc, `update tasks set state = $2 where id = $1::uuid`, id, closed)
		_, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, "")
		wantCode(t, err, codes.FailedPrecondition)
	}
	execSQL(t, sc, `update tasks set state = 'backlog' where id = $1::uuid`, id)
	if _, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, ""); err != nil {
		t.Fatalf("handoff: %v", err)
	}
	_, err = handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, "again")
	wantCode(t, err, codes.FailedPrecondition) // already assigned to Aman
	if n := handoffRows(t, sc, id); n != 1 {
		t.Fatalf("expected 1 row, got %d", n)
	}
}

func TestAnAgentCannotHandOffATask(t *testing.T) {
	agent := botOf("Triage bot", identitypb.Role_ROLE_ADMIN)
	sc := newScene(t, agent)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)

	_, err := handoffTo(sc, adminCtx(agent), keyOf(task), sc.aman, "")
	wantCode(t, err, codes.PermissionDenied)
	if n := handoffRows(t, sc, id); n != 0 {
		t.Fatalf("expected no handoff, found %d rows", n)
	}
	if n := countRows(t, sc, `select count(*) from tasks where id = $1::uuid and assignee_id is null and state = 'backlog'`, id); n != 1 {
		t.Fatal("the task must stay unassigned in Backlog")
	}
}

func TestHandoffNeedsNoIdentityAndStopsOnArchivedProjects(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	if _, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.aman, ""); err != nil {
		t.Fatalf("a handoff must not need Identity: %v", err)
	}
	archiveProject(t, sc)
	_, err := handoffTo(sc, mentorOf(sc.riya), keyOf(task), sc.kiran, "")
	wantCode(t, err, codes.FailedPrecondition)
	if n := handoffRows(t, sc, id); n != 1 {
		t.Fatalf("an archived project is read-only, expected 1 row, got %d", n)
	}
}
