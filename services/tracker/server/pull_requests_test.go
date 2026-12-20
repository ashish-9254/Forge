package server

import (
	"context"
	"fmt"
	"testing"

	trackerpb "tracker/gen/go/tracker"
)

func viewTask(t *testing.T, sc scene, ctx context.Context, ref string) *trackerpb.Task {
	t.Helper()
	got, err := sc.srv.GetTask(ctx, &trackerpb.GetTaskRequest{Task: ref})
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return got
}

func TestGetTaskShowsTheCurrentPullRequestWithItsChecksAndStaleFlags(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	key := viewTask(t, sc, mentorOf(sc.riya), l.id).GetSummary().GetKey()
	sent := 0
	send := func(event string, payload []byte) {
		t.Helper()
		sent++
		if err := recordEvent(sc, fmt.Sprintf("v-%d", sent), event, payload); err != nil {
			t.Fatalf("%s: %v", event, err)
		}
	}
	send("workflow_run", runPayload(l.repo, "ci", "completed", "completed", "success", "s1", l.number))
	send("workflow_run", runPayload(l.repo, "ai-review", "completed", "completed", "success", "s1", l.number))
	send("pull_request_review", reviewPayload(l.repo, l.number, "submitted", "s1", 1, "Two gaps.\n<!-- forge-review notes=3 -->", true))

	prs := viewTask(t, sc, mentorOf(sc.riya), l.id).GetPullRequests()
	if len(prs) != 1 {
		t.Fatalf("expected 1 pull request, got %d", len(prs))
	}
	pr := prs[0]
	if pr.GetNumber() != int32(l.number) || pr.GetState() != trackerpb.PullRequestState_PULL_REQUEST_STATE_OPEN ||
		pr.GetHeadSha() != "s1" || !pr.GetIsCurrent() || pr.GetUrl() == "" {
		t.Fatalf("unexpected pull request %v", pr)
	}
	runs := pr.GetCiRuns()
	if len(runs) != 2 || runs[0].GetWorkflow() != trackerpb.CiWorkflow_CI_WORKFLOW_CI || runs[1].GetWorkflow() != trackerpb.CiWorkflow_CI_WORKFLOW_AI_REVIEW {
		t.Fatalf("expected the ci run, then the ai_review run, got %v", runs)
	}
	for _, r := range runs {
		if r.GetStatus() != "done" || r.GetConclusion() != "passed" || r.GetStale() || r.GetRunUrl() == "" || r.GetHeadSha() != "s1" {
			t.Fatalf("unexpected run %v", r)
		}
	}
	review := pr.GetLatestReview()
	if review.GetSummary() != "Two gaps." || review.GetNotesCount() != 3 || review.GetStale() || review.GetHeadSha() != "s1" ||
		review.GetCreatedAt() == nil || review.GetReviewUrl() == "" {
		t.Fatalf("unexpected review %v", review)
	}

	// A push: every result now describes an older commit.
	send("pull_request", prPayload(l.repo, l.number, "synchronize", key+": Draw the map", "chk-map", "s2", false, false, false))
	pr = viewTask(t, sc, mentorOf(sc.riya), l.id).GetPullRequests()[0]
	if pr.GetHeadSha() != "s2" || !pr.GetCiRuns()[0].GetStale() || !pr.GetCiRuns()[1].GetStale() || !pr.GetLatestReview().GetStale() {
		t.Fatalf("after a push the old results must be stale, got %v", pr)
	}

	// The new commit's CI starts: it replaces the old ci run, the others stay stale.
	send("workflow_run", runPayload(l.repo, "ci", "requested", "queued", "", "s2", l.number))
	execSQL(t, sc, `update ci_runs c set started_at = '2026-12-20T10:00:00Z' from pull_requests p
		where p.id = c.pull_request_id and p.task_id = $1::uuid and c.head_sha = 's2'`, l.id)
	pr = viewTask(t, sc, mentorOf(sc.riya), l.id).GetPullRequests()[0]
	ci, ai := pr.GetCiRuns()[0], pr.GetCiRuns()[1]
	if ci.GetHeadSha() != "s2" || ci.GetStatus() != "queued" || ci.GetStale() {
		t.Fatalf("expected the fresh ci run for s2, got %v", ci)
	}
	if ai.GetHeadSha() != "s1" || !ai.GetStale() || !pr.GetLatestReview().GetStale() {
		t.Fatalf("expected the ai_review run and the review to stay stale, got %v and %v", ai, pr.GetLatestReview())
	}
}

func TestPullRequestsAreListedWithTheCurrentOneFirst(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc) // pull request 11, open
	key := viewTask(t, sc, mentorOf(sc.riya), l.id).GetSummary().GetKey()
	for i, p := range []struct {
		number         int
		title          string
		closed, merged bool
	}{{12, ": Second try", false, false}, {13, ": Old try", false, false}, {13, ": Old try", true, true}} {
		payload := prPayload(l.repo, p.number, map[bool]string{false: "opened", true: "closed"}[p.closed], key+p.title, "b", "x", false, p.closed, p.merged)
		if err := recordEvent(sc, fmt.Sprintf("o-%d", i), "pull_request", payload); err != nil {
			t.Fatal(err)
		}
	}
	// The merged one is the most recently updated, which must not put it first.
	for number, ahead := range map[int]string{11: "0 seconds", 12: "1 hour", 13: "2 hours"} {
		execSQL(t, sc, `update pull_requests set updated_at = now() + $3::interval where number = $1 and project_id = (select id from projects where key = $2)`, number, sc.key, ahead)
	}

	prs := viewTask(t, sc, mentorOf(sc.riya), l.id).GetPullRequests()
	if len(prs) != 3 {
		t.Fatalf("expected 3 pull requests, got %d", len(prs))
	}
	wantNumbers := []int32{12, 11, 13}
	wantStates := []trackerpb.PullRequestState{
		trackerpb.PullRequestState_PULL_REQUEST_STATE_OPEN, trackerpb.PullRequestState_PULL_REQUEST_STATE_OPEN, trackerpb.PullRequestState_PULL_REQUEST_STATE_MERGED,
	}
	for i, pr := range prs {
		if pr.GetNumber() != wantNumbers[i] || pr.GetState() != wantStates[i] || pr.GetIsCurrent() != (i == 0) {
			t.Errorf("position %d: expected #%d %v current=%v, got #%d %v current=%v", i, wantNumbers[i], wantStates[i], i == 0, pr.GetNumber(), pr.GetState(), pr.GetIsCurrent())
		}
	}
}

func TestADeveloperSeesTheChecksAndEveryTaskReplyCarriesThem(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	plain := newTask(t, sc, nil)
	if got := viewTask(t, sc, developerOf(sc.aman), keyOf(plain)).GetPullRequests(); len(got) != 0 {
		t.Fatalf("a task with no pull request has none, got %v", got)
	}

	l := linkedPullRequest(t, sc)
	if err := recordEvent(sc, "d-1", "workflow_run", runPayload(l.repo, "ci", "completed", "completed", "failure", "s1", l.number)); err != nil {
		t.Fatal(err)
	}
	review := reviewPayload(l.repo, l.number, "submitted", "s1", 1, "One gap.\n<!-- forge-review notes=1 -->", true)
	if err := recordEvent(sc, "d-2", "pull_request_review", review); err != nil {
		t.Fatal(err)
	}

	prs := viewTask(t, sc, developerOf(sc.aman), l.id).GetPullRequests()
	if len(prs) != 1 || len(prs[0].GetCiRuns()) != 1 || prs[0].GetCiRuns()[0].GetConclusion() != "failed" || prs[0].GetLatestReview().GetNotesCount() != 1 {
		t.Fatalf("a developer sees the same checks and review, got %v", prs)
	}

	res, err := handoffTo(sc, mentorOf(sc.riya), l.id, sc.aman, "")
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if got := res.GetTask().GetPullRequests(); len(got) != 1 || got[0].GetNumber() != int32(l.number) {
		t.Fatalf("a task returned by a write call carries its pull requests too, got %v", got)
	}
}
