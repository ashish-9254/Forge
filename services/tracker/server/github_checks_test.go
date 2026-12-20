package server

import (
	"encoding/json"
	"fmt"
	"testing"

	trackerpb "tracker/gen/go/tracker"
)

type linked struct {
	id     string // the task's id
	repo   string
	number int // the pull request's number
}

// linkedPullRequest gives a new task a pull request (at commit s1) through the webhook.
func linkedPullRequest(t *testing.T, sc scene) linked {
	t.Helper()
	task := newTask(t, sc, nil)
	repo := newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	l := linked{id: taskID(task), repo: repo, number: 11}
	payload := prPayload(repo, l.number, "opened", keyOf(task)+": Draw the map", "chk-map", "s1", false, false, false)
	if err := recordPR(sc, viaGateway(), "link-"+l.id[:8], payload); err != nil {
		t.Fatalf("link: %v", err)
	}
	return l
}

func recordEvent(sc scene, delivery, event string, payload []byte) error {
	_, err := sc.srv.RecordGithubEvent(viaGateway(), &trackerpb.RecordGithubEventRequest{DeliveryId: delivery, EventName: event, Payload: payload})
	return err
}

func runPayload(repo, name, action, status, conclusion, sha string, numbers ...int) []byte {
	var prs []map[string]any
	for _, n := range numbers {
		prs = append(prs, map[string]any{"number": n})
	}
	run := map[string]any{
		"name": name, "head_sha": sha, "status": status, "html_url": "https://github.com/" + repo + "/actions/runs/1",
		"run_started_at": "2026-12-19T10:00:00Z", "updated_at": "2026-12-19T10:05:00Z", "pull_requests": prs,
	}
	if conclusion != "" {
		run["conclusion"] = conclusion
	}
	body, _ := json.Marshal(map[string]any{"action": action, "workflow_run": run, "repository": map[string]any{"full_name": repo}})
	return body
}

func reviewPayload(repo string, number int, action, sha string, reviewID int, text string, bot bool) []byte {
	kind := "User"
	if bot {
		kind = "Bot"
	}
	body, _ := json.Marshal(map[string]any{
		"action": action,
		"review": map[string]any{
			"html_url":  fmt.Sprintf("https://github.com/%s/pull/%d#pullrequestreview-%d", repo, number, reviewID),
			"commit_id": sha, "body": text, "user": map[string]any{"type": kind},
		},
		"pull_request": map[string]any{"number": number},
		"repository":   map[string]any{"full_name": repo},
	})
	return body
}

func ciRunsOf(t *testing.T, sc scene, forTask, workflow, sha string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from ci_runs c join pull_requests p on p.id = c.pull_request_id
		where p.task_id = $1::uuid and c.workflow = $2 and c.head_sha = $3`, forTask, workflow, sha)
}

func TestACiRunIsFollowedPerCommitAndReportedWhenItFinishes(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	sent := 0
	send := func(action, status, conclusion, sha string) {
		t.Helper()
		sent++
		if err := recordEvent(sc, fmt.Sprintf("ci-%d", sent), "workflow_run", runPayload(l.repo, "ci", action, status, conclusion, sha, l.number)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	runIs := func(sha, status, conclusion string) {
		t.Helper()
		n := countRows(t, sc, `select count(*) from ci_runs c join pull_requests p on p.id = c.pull_request_id
			where p.task_id = $1::uuid and c.workflow = 'ci' and c.head_sha = $2 and c.status = $3 and coalesce(c.conclusion, '') = $4`, l.id, sha, status, conclusion)
		if n != 1 {
			t.Fatalf("expected the run at %s to be %s/%q", sha, status, conclusion)
		}
	}
	results := func(conclusion string) int {
		t.Helper()
		return countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'ci_result'
			and data->>'conclusion' = $2 and data->>'workflow' = 'ci' and actor_id is null and visibility = 'public'
			and link_url = $3`, l.id, conclusion, "https://github.com/"+l.repo+"/actions/runs/1")
	}

	send("requested", "queued", "", "s1")
	runIs("s1", "queued", "")
	send("in_progress", "in_progress", "", "s1")
	runIs("s1", "running", "")
	send("completed", "completed", "success", "s1")
	runIs("s1", "done", "passed")
	if n := results("passed"); n != 1 {
		t.Fatalf("expected one passed ci_result, got %d", n)
	}
	send("completed", "completed", "success", "s1") // the same result under another delivery id
	if n := results("passed"); n != 1 {
		t.Fatalf("a repeated result adds nothing, got %d entries", n)
	}
	if n := ciRunsOf(t, sc, l.id, "ci", "s1"); n != 1 {
		t.Fatalf("one row per commit, got %d", n)
	}

	send("requested", "queued", "", "s2") // a new commit starts its own run
	send("completed", "completed", "failure", "s2")
	runIs("s2", "done", "failed")
	runIs("s1", "done", "passed") // the older run stays as it was
	if n := results("failed"); n != 1 {
		t.Fatalf("expected one failed ci_result, got %d", n)
	}

	send("completed", "completed", "cancelled", "s3")
	runIs("s3", "done", "")
	if n := timelineCount(t, sc, l.id, "ci_result"); n != 2 {
		t.Fatalf("a cancelled run has no result to report, expected 2 ci_result entries, got %d", n)
	}
}

func TestARunIsMatchedToItsPullRequestByNumberOrByCommit(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	run := func(delivery, sha string, numbers ...int) {
		t.Helper()
		if err := recordEvent(sc, delivery, "workflow_run", runPayload(l.repo, "ci", "completed", "completed", "success", sha, numbers...)); err != nil {
			t.Fatalf("%s: %v", delivery, err)
		}
	}

	run("m1", "s1") // GitHub lists no pull request (a fork); the commit is the pull request's head
	if n := ciRunsOf(t, sc, l.id, "ci", "s1"); n != 1 {
		t.Fatalf("expected the run matched by commit, got %d", n)
	}
	run("m2", "old") // a commit no pull request has, and no list: nothing to attach it to
	if n := ciRunsOf(t, sc, l.id, "ci", "old"); n != 0 {
		t.Fatalf("expected the run to be ignored, got %d", n)
	}
	run("m3", "old", l.number) // an older commit that GitHub ties to the pull request
	if n := ciRunsOf(t, sc, l.id, "ci", "old"); n != 1 {
		t.Fatalf("expected the older run to be kept, got %d", n)
	}
	run("m4", "s1", 999) // a pull request Forge does not know
	if n := countRows(t, sc, `select count(*) from ci_runs c join pull_requests p on p.id = c.pull_request_id where p.task_id = $1::uuid`, l.id); n != 2 {
		t.Fatalf("expected 2 runs in all, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from processed_events where event_id = 'm4'`); n != 0 {
		t.Fatal("an ignored delivery must stay unrecorded")
	}
}

func TestOnlyTheCiAndAiReviewWorkflowsAreRecorded(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	for i, name := range []string{"lint", "AI-Review", "ai_review", "CI"} {
		payload := runPayload(l.repo, name, "completed", "completed", "success", "s1", l.number)
		if err := recordEvent(sc, fmt.Sprintf("w-%d", i), "workflow_run", payload); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if n := ciRunsOf(t, sc, l.id, "ai_review", "s1"); n != 1 {
		t.Fatalf("both spellings of ai-review are one row, got %d", n)
	}
	if n := ciRunsOf(t, sc, l.id, "ci", "s1"); n != 1 {
		t.Fatalf("expected one ci row, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from ci_runs c join pull_requests p on p.id = c.pull_request_id where p.task_id = $1::uuid`, l.id); n != 2 {
		t.Fatalf("the lint workflow must not be recorded, got %d rows", n)
	}
	if n := countRows(t, sc, `select count(*) from processed_events where event_id = 'w-0'`); n != 0 {
		t.Fatal("an ignored delivery must stay unrecorded")
	}
}

func TestOnlyABotsMarkedReviewIsRecordedAsTheAiReview(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	url := fmt.Sprintf("https://github.com/%s/pull/%d#pullrequestreview-1", l.repo, l.number)
	body := "Looks fine overall.\n\n<!-- forge-review notes=3 -->"
	send := func(delivery string, number int, action, sha string, reviewID int, text string, bot bool) {
		t.Helper()
		if err := recordEvent(sc, delivery, "pull_request_review", reviewPayload(l.repo, number, action, sha, reviewID, text, bot)); err != nil {
			t.Fatalf("%s: %v", delivery, err)
		}
	}
	reviews := func() int {
		t.Helper()
		return countRows(t, sc, `select count(*) from pr_reviews r join pull_requests p on p.id = r.pull_request_id where p.task_id = $1::uuid`, l.id)
	}

	send("r1", l.number, "submitted", "s1", 1, body, true)
	stored := countRows(t, sc, `select count(*) from pr_reviews r join pull_requests p on p.id = r.pull_request_id
		where p.task_id = $1::uuid and r.summary = 'Looks fine overall.' and r.notes_count = 3 and r.head_sha = 's1' and r.review_url = $2`, l.id, url)
	if stored != 1 {
		t.Fatal("expected the review with its summary, note count, commit and url")
	}
	onTimeline := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'agent_review'
		and actor_id is null and visibility = 'public' and link_url = $2 and (data->>'notes_count')::int = 3
		and data->>'summary' = 'Looks fine overall.' and data->>'head_sha' = 's1'`, l.id, url)
	if onTimeline != 1 {
		t.Fatal("expected one public agent_review entry without an actor")
	}

	send("r2", l.number, "submitted", "s1", 1, body, true)             // the same review, another delivery
	send("r3", l.number, "submitted", "s1", 2, body, false)            // a person, even with the marker
	send("r4", l.number, "submitted", "s1", 3, "No marker here", true) // a bot without the marker
	send("r5", l.number, "edited", "s1", 4, body, true)                // not a new review
	send("r6", l.number, "dismissed", "s1", 5, body, true)             // not a new review
	send("r7", 999, "submitted", "s1", 6, body, true)                  // a pull request Forge does not know
	if n := reviews(); n != 1 {
		t.Fatalf("only the first review counts, got %d stored", n)
	}
	if n := timelineCount(t, sc, l.id, "agent_review"); n != 1 {
		t.Fatalf("expected one agent_review entry, got %d", n)
	}

	send("r8", l.number, "submitted", "s0", 7, "Old commit.\n<!-- forge-review -->", true) // a review of an older commit is kept
	if n := countRows(t, sc, `select count(*) from pr_reviews r join pull_requests p on p.id = r.pull_request_id
		where p.task_id = $1::uuid and r.head_sha = 's0' and r.notes_count = 0`, l.id); n != 1 {
		t.Fatal("expected the review of the older commit, with 0 notes")
	}
}

func TestGithubChecksOfAnArchivedProjectAreIgnored(t *testing.T) {
	sc := newScene(t)
	l := linkedPullRequest(t, sc)
	archiveProject(t, sc)

	if err := recordEvent(sc, "a1", "workflow_run", runPayload(l.repo, "ci", "completed", "completed", "success", "s1", l.number)); err != nil {
		t.Fatalf("an archived project is ignored, not an error: %v", err)
	}
	if err := recordEvent(sc, "a2", "pull_request_review", reviewPayload(l.repo, l.number, "submitted", "s1", 1, "Fine.\n<!-- forge-review -->", true)); err != nil {
		t.Fatalf("an archived project is ignored, not an error: %v", err)
	}
	if n := ciRunsOf(t, sc, l.id, "ci", "s1"); n != 0 {
		t.Fatalf("expected no run, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from pr_reviews r join pull_requests p on p.id = r.pull_request_id where p.task_id = $1::uuid`, l.id); n != 0 {
		t.Fatalf("expected no review, got %d", n)
	}
}
