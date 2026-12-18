package server

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

// reviewable is a task Aman could submit: in progress, assigned to him, with acceptance criteria,
// in a project that has a GitHub repository and an open pull request.
type reviewable struct {
	task *trackerpb.Task
	id   string // the task's id
	repo string
	pr   string // the pull request's id
}

func readyForReview(t *testing.T, sc scene) reviewable {
	t.Helper()
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.AcceptanceCriteria = "1. The map shows every tile" })
	id := taskID(task)
	repo := newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	assign(t, sc, id, idOf(sc.aman), "in_progress")
	return reviewable{task: task, id: id, repo: repo, pr: linkPR(t, sc, id, 1, "open", "sha-1")}
}

// linkPR adds a pull request row to a task (nothing links them yet except this) and returns its id.
func linkPR(t *testing.T, sc scene, forTask string, number int, state, sha string) string {
	t.Helper()
	id := uuid.NewString()
	execSQL(t, sc, `
		insert into pull_requests (id, task_id, project_id, number, url, title, state, head_sha)
		select $1::uuid, t.id, t.project_id, $3::int, 'https://github.com/example/pull/' || $3::int::text, 'Draw the map', $4, $5
		from tasks t where t.id = $2::uuid`, id, forTask, number, state, sha)
	return id
}

func submitFor(sc scene, ctx context.Context, task string) (*trackerpb.Task, error) {
	return sc.srv.SubmitForReview(ctx, &trackerpb.SubmitForReviewRequest{Task: task})
}

func reReviewOf(sc scene, ctx context.Context, task string) (*trackerpb.Task, error) {
	return sc.srv.RequestReReview(ctx, &trackerpb.RequestReReviewRequest{Task: task})
}

func approveWith(sc scene, ctx context.Context, task, note string) (*trackerpb.Task, error) {
	return sc.srv.ApproveTask(ctx, &trackerpb.ApproveTaskRequest{Task: task, Note: note})
}

func wantNamed(t *testing.T, name string, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Errorf("%s: expected %v, got %v (%v)", name, want, got, err)
	}
}

func TestTheAssigneeSubmitsATaskForReview(t *testing.T) {
	sc := newScene(t)
	r := readyForReview(t, sc)

	got, err := submitFor(sc, developerOf(sc.aman), keyOf(r.task))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if got.GetSummary().GetState() != trackerpb.TaskState_TASK_STATE_IN_REVIEW {
		t.Fatalf("expected In Review, got %v", got.GetSummary().GetState())
	}
	moved := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'state_changed'
		and data->>'from' = 'in_progress' and data->>'to' = 'in_review' and data->>'head_sha' = 'sha-1' and (data->>'pr_number')::int = 1`, r.id)
	if moved != 1 {
		t.Fatalf("expected one state_changed entry with the pull request, got %d", moved)
	}
	submitted := eventsOfType(t, sc, r.id, "task.submitted_for_review")
	if len(submitted) != 1 {
		t.Fatalf("expected 1 task.submitted_for_review event, got %d", len(submitted))
	}
	p := submitted[0].GetTaskSubmittedForReview()
	if p.GetGithubRepo() != r.repo || p.GetPrNumber() != 1 || p.GetHeadSha() != "sha-1" || p.GetActorId() != idOf(sc.aman) || p.GetKey() != keyOf(r.task) {
		t.Fatalf("unexpected event %v", p)
	}
	if n := len(eventsOfType(t, sc, r.id, "task.state_changed")); n != 0 {
		t.Fatalf("submitting has its own event, so no task.state_changed, got %d", n)
	}
}

func TestSubmitForReviewNeedsEachOfItsConditions(t *testing.T) {
	sc := newScene(t)
	r := readyForReview(t, sc)
	key := keyOf(r.task)
	asAman := developerOf(sc.aman)

	wantNamed(t, "a mentor who is not the assignee", func() error { _, err := submitFor(sc, mentorOf(sc.riya), key); return err }(), codes.PermissionDenied)
	wantNamed(t, "an admin who is not the assignee", func() error { _, err := submitFor(sc, adminCtx(sc.admin), key); return err }(), codes.PermissionDenied)
	readOnly := callerCtx(idOf(sc.aman), []string{"tasks:read"}, "developer")
	wantNamed(t, "a read-only token", func() error { _, err := submitFor(sc, readOnly, key); return err }(), codes.PermissionDenied)
	wantNamed(t, "a mentor of another project", func() error { _, err := submitFor(sc, mentorOf(sc.sana), key); return err }(), codes.NotFound)

	broken := []struct{ name, breakIt, fixIt string }{
		{"a task not started", `update tasks set state = 'todo' where id = $1::uuid`, `update tasks set state = 'in_progress' where id = $1::uuid`},
		{"no acceptance criteria", `update tasks set acceptance_criteria = null where id = $1::uuid`, `update tasks set acceptance_criteria = '1. Works' where id = $1::uuid`},
		{"a closed pull request", `update pull_requests set state = 'closed' where task_id = $1::uuid`, `update pull_requests set state = 'open' where task_id = $1::uuid`},
	}
	for _, c := range broken {
		execSQL(t, sc, c.breakIt, r.id)
		_, err := submitFor(sc, asAman, key)
		wantNamed(t, c.name, err, codes.FailedPrecondition)
		execSQL(t, sc, c.fixIt, r.id)
	}
	execSQL(t, sc, `update projects set github_repo = null where key = $1`, sc.key)
	_, err := submitFor(sc, asAman, key)
	wantNamed(t, "no repository", err, codes.FailedPrecondition)
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, r.repo)

	if n := countRows(t, sc, `select count(*) from tasks where id = $1::uuid and state = 'in_progress'`, r.id); n != 1 {
		t.Fatal("refused submissions must leave the task In Progress")
	}
	if n := len(eventsOfType(t, sc, r.id, "task.submitted_for_review")); n != 0 {
		t.Fatalf("refused submissions publish nothing, got %d events", n)
	}

	if _, err := submitFor(sc, asAman, key); err != nil {
		t.Fatalf("with everything in place it works: %v", err)
	}
	_, err = submitFor(sc, asAman, key)
	wantNamed(t, "already in review", err, codes.FailedPrecondition)
}

func TestAReReviewIsRequestedOnlyWhileInReviewAndOnlyForANewCommit(t *testing.T) {
	sc := newScene(t)
	r := readyForReview(t, sc)
	key := keyOf(r.task)
	asAman := developerOf(sc.aman)

	_, err := reReviewOf(sc, asAman, key)
	wantNamed(t, "not in review yet", err, codes.FailedPrecondition)
	if _, err := submitFor(sc, asAman, key); err != nil {
		t.Fatalf("submit: %v", err)
	}
	_, err = reReviewOf(sc, mentorOf(sc.riya), key)
	wantNamed(t, "a mentor who is not the assignee", err, codes.PermissionDenied)

	if _, err := reReviewOf(sc, asAman, key); err != nil {
		t.Fatalf("a review that never arrived can be requested again: %v", err)
	}
	if n := timelineCount(t, sc, r.id, "re_review_requested"); n != 1 {
		t.Fatalf("expected 1 re_review_requested entry, got %d", n)
	}

	execSQL(t, sc, `insert into pr_reviews (id, pull_request_id, head_sha, summary) values ($1::uuid, $2::uuid, 'sha-1', 'fine')`, uuid.NewString(), r.pr)
	_, err = reReviewOf(sc, asAman, key)
	wantNamed(t, "the commit is already reviewed", err, codes.FailedPrecondition)

	execSQL(t, sc, `update pull_requests set head_sha = 'sha-2' where id = $1::uuid`, r.pr)
	got, err := reReviewOf(sc, asAman, key)
	if err != nil || got.GetSummary().GetState() != trackerpb.TaskState_TASK_STATE_IN_REVIEW {
		t.Fatalf("a new commit can be reviewed, got %v, %v", got.GetSummary().GetState(), err)
	}
	all := eventsOfType(t, sc, r.id, "task.submitted_for_review")
	onNewCommit := 0
	for _, e := range all {
		if e.GetTaskSubmittedForReview().GetHeadSha() == "sha-2" {
			onNewCommit++
		}
	}
	if len(all) != 3 || onNewCommit != 1 {
		t.Fatalf("expected 3 events (submit and two re-reviews), 1 of them for sha-2, got %d and %d", len(all), onNewCommit)
	}
}

func TestAMentorApprovesATaskInReview(t *testing.T) {
	sc := newScene(t)
	r := readyForReview(t, sc)
	key := keyOf(r.task)
	if _, err := submitFor(sc, developerOf(sc.aman), key); err != nil {
		t.Fatalf("submit: %v", err)
	}
	note := "Looks right, nice work " + r.id[:8]

	got, err := approveWith(sc, mentorOf(sc.riya), key, "  "+note+"  ")
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if got.GetSummary().GetState() != trackerpb.TaskState_TASK_STATE_DONE {
		t.Fatalf("expected Done, got %v", got.GetSummary().GetState())
	}
	onTimeline := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'approved'
		and data->>'self_approved' = 'false' and data->>'note' = $2`, r.id, note)
	if onTimeline != 1 {
		t.Fatal("expected one approved entry with the note and self_approved false")
	}
	approved := eventsOfType(t, sc, r.id, "task.approved")
	if len(approved) != 1 {
		t.Fatalf("expected 1 task.approved event, got %d", len(approved))
	}
	p := approved[0].GetTaskApproved()
	if p.GetApproverId() != idOf(sc.riya) || p.GetSelfApproved() || p.GetKey() != key {
		t.Fatalf("unexpected event %v", p)
	}
	if n := len(eventsOfType(t, sc, r.id, "task.state_changed")); n != 0 {
		t.Fatalf("approval has its own event, so no task.state_changed, got %d", n)
	}
	if leaked := eventsAbout(t, sc.db, note); len(leaked) != 0 {
		t.Fatal("the approval note must never appear in an event")
	}
	_, err = approveWith(sc, mentorOf(sc.riya), key, "")
	wantNamed(t, "a done task", err, codes.FailedPrecondition)
}

func TestApprovalRules(t *testing.T) {
	agent := botOf("Review bot", identitypb.Role_ROLE_ADMIN)
	sc := newScene(t, agent)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asMentor)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	withCriteria := func(r *trackerpb.CreateTaskRequest) { r.AcceptanceCriteria = "1. Works" }
	task := newTask(t, sc, withCriteria)
	id, key := taskID(task), keyOf(task)
	assign(t, sc, id, idOf(sc.aman), "in_review")

	refuse := func(name string, ctx context.Context, want codes.Code) {
		t.Helper()
		_, err := approveWith(sc, ctx, key, "")
		wantNamed(t, name, err, want)
	}
	refuse("a developer", developerOf(sc.aman), codes.PermissionDenied)
	refuse("a mentor of another project", mentorOf(sc.sana), codes.NotFound)
	refuse("a read-only token", callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), codes.PermissionDenied)
	refuse("a token without the approve scope", callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), codes.PermissionDenied)
	refuse("an agent", adminCtx(agent), codes.PermissionDenied)

	execSQL(t, sc, `update tasks set state = 'in_progress' where id = $1::uuid`, id)
	refuse("a task still in progress", mentorOf(sc.riya), codes.FailedPrecondition)
	execSQL(t, sc, `update tasks set state = 'in_review', acceptance_criteria = null where id = $1::uuid`, id)
	refuse("a task with no acceptance criteria", mentorOf(sc.riya), codes.FailedPrecondition)
	execSQL(t, sc, `update tasks set acceptance_criteria = '1. Works' where id = $1::uuid`, id)
	if n := countRows(t, sc, `select count(*) from tasks where id = $1::uuid and state = 'in_review'`, id); n != 1 {
		t.Fatal("refused approvals must leave the task In Review")
	}
	if n := len(eventsOfType(t, sc, id, "task.approved")); n != 0 {
		t.Fatalf("refused approvals publish nothing, got %d events", n)
	}

	withScope := callerCtx(idOf(sc.riya), []string{"tasks:approve"}, "mentor")
	if _, err := approveWith(sc, withScope, key, ""); err != nil {
		t.Fatalf("a token that carries tasks:approve may approve: %v", err)
	}

	own := newTask(t, sc, withCriteria)
	assign(t, sc, taskID(own), idOf(sc.kiran), "in_review")
	if _, err := approveWith(sc, mentorOf(sc.kiran), keyOf(own), ""); err != nil {
		t.Fatalf("a mentor may approve their own task: %v", err)
	}
	ownMarked := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'approved' and data->>'self_approved' = 'true'`, taskID(own))
	if ownMarked != 1 {
		t.Fatal("self-approval must be marked on the timeline")
	}
	if evs := eventsOfType(t, sc, taskID(own), "task.approved"); len(evs) != 1 || !evs[0].GetTaskApproved().GetSelfApproved() {
		t.Fatalf("self-approval must be marked in the event, got %v", evs)
	}

	third := newTask(t, sc, withCriteria)
	assign(t, sc, taskID(third), idOf(sc.aman), "in_review")
	if _, err := approveWith(sc, adminCtx(sc.admin), keyOf(third), ""); err != nil {
		t.Fatalf("an admin may approve: %v", err)
	}
}

func TestReviewCallsNeedNoIdentityAndStopOnArchivedProjects(t *testing.T) {
	sc := newScene(t)
	r := readyForReview(t, sc)
	key := keyOf(r.task)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	if _, err := submitFor(sc, developerOf(sc.aman), key); err != nil {
		t.Fatalf("submitting must not need Identity: %v", err)
	}
	archiveProject(t, sc)
	_, err := reReviewOf(sc, developerOf(sc.aman), key)
	wantNamed(t, "re-review in an archived project", err, codes.FailedPrecondition)
	_, err = approveWith(sc, mentorOf(sc.riya), key, "")
	wantNamed(t, "approval in an archived project", err, codes.FailedPrecondition)
	if n := countRows(t, sc, `select count(*) from tasks where id = $1::uuid and state = 'in_review'`, r.id); n != 1 {
		t.Fatal("an archived project is read-only, so the task must stay In Review")
	}
}
