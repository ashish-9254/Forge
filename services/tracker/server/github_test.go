package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	trackerpb "tracker/gen/go/tracker"
)

func viaGateway() context.Context { return auth.WithGateway(context.Background(), "corr-test") }

func prPayload(repo string, number int, action, title, branch, sha string, draft, closed, merged bool) []byte {
	state := "open"
	if closed {
		state = "closed"
	}
	body, _ := json.Marshal(map[string]any{
		"action": action, "number": number,
		"pull_request": map[string]any{
			"number": number, "html_url": fmt.Sprintf("https://github.com/%s/pull/%d", repo, number),
			"title": title, "state": state, "draft": draft, "merged": merged,
			"head": map[string]any{"ref": branch, "sha": sha},
		},
		"repository": map[string]any{"full_name": repo},
	})
	return body
}

func recordPR(sc scene, ctx context.Context, delivery string, payload []byte) error {
	_, err := sc.srv.RecordGithubEvent(ctx, &trackerpb.RecordGithubEventRequest{DeliveryId: delivery, EventName: "pull_request", Payload: payload})
	return err
}

func prRows(t *testing.T, sc scene, forTask string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from pull_requests where task_id = $1::uuid`, forTask)
}

func TestAnOpenedPullRequestLinksToTheTaskInItsTitle(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	id, repo := taskID(task), newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")} // a webhook needs no Identity
	url := "https://github.com/" + repo + "/pull/7"
	delivery := "delivery-" + id[:8]

	opened := prPayload(repo, 7, "opened", keyOf(task)+": Draw the map", "feature/draw-map", "sha-1", false, false, false)
	if err := recordPR(sc, viaGateway(), delivery, opened); err != nil {
		t.Fatalf("record: %v", err)
	}
	row := countRows(t, sc, `select count(*) from pull_requests where task_id = $1::uuid and number = 7 and state = 'open'
		and head_sha = 'sha-1' and branch = 'feature/draw-map' and url = $2`, id, url)
	if row != 1 {
		t.Fatalf("expected one linked pull request, got %d", row)
	}
	linked := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'pr_linked'
		and actor_id is null and visibility = 'public' and link_url = $2 and (data->>'number')::int = 7`, id, url)
	if linked != 1 {
		t.Fatalf("expected one pr_linked entry without an actor, got %d", linked)
	}

	if err := recordPR(sc, viaGateway(), delivery+"-again", opened); err != nil {
		t.Fatalf("the same pull request again: %v", err)
	}
	merged := prPayload(repo, 7, "closed", keyOf(task)+": Draw the map", "feature/draw-map", "sha-1", false, true, true)
	if err := recordPR(sc, viaGateway(), delivery, merged); err != nil { // a used delivery id with other content
		t.Fatalf("a used delivery id: %v", err)
	}
	if n := prRows(t, sc, id); n != 1 {
		t.Fatalf("expected still 1 pull request, got %d", n)
	}
	if n := timelineCount(t, sc, id, "pr_linked"); n != 1 {
		t.Fatalf("expected still 1 pr_linked entry, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from pull_requests where task_id = $1::uuid and state = 'open'`, id); n != 1 {
		t.Fatal("a delivery id that was handled before must change nothing")
	}
	if n := countRows(t, sc, `select count(*) from processed_events where event_id = $1`, delivery); n != 1 {
		t.Fatalf("expected the delivery to be recorded once, got %d", n)
	}
}

func TestAPullRequestIsLinkedByItsBranchToo(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	id, repo := taskID(task), newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)

	branch := strings.ToLower(keyOf(task)) + "-draw-the-map"
	if err := recordPR(sc, viaGateway(), "d-branch", prPayload(repo, 3, "opened", "Draw the map", branch, "sha-1", true, false, false)); err != nil {
		t.Fatalf("record: %v", err)
	}
	if n := countRows(t, sc, `select count(*) from pull_requests where task_id = $1::uuid and state = 'draft'`, id); n != 1 {
		t.Fatalf("expected one draft pull request linked by its branch, got %d", n)
	}
}

func TestAPullRequestIsFollowedThroughItsLife(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	id, repo := taskID(task), newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	title := keyOf(task) + ": Draw the map"
	send := func(delivery, action, sha string, draft, closed, merged bool) {
		t.Helper()
		if err := recordPR(sc, viaGateway(), delivery, prPayload(repo, 5, action, title, "chk-map", sha, draft, closed, merged)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	state := func(want, sha string) {
		t.Helper()
		if n := countRows(t, sc, `select count(*) from pull_requests where task_id = $1::uuid and state = $2 and head_sha = $3`, id, want, sha); n != 1 {
			t.Fatalf("expected the pull request to be %s at %s", want, sha)
		}
	}

	send("d1", "opened", "s1", true, false, false)
	state("draft", "s1")
	send("d2", "ready_for_review", "s1", false, false, false)
	state("ready", "s1")
	send("d3", "synchronize", "s2", false, false, false)
	state("ready", "s2") // a push does not undo ready
	send("d4", "edited", "s2", false, false, false)
	send("d5", "closed", "s2", false, true, true)
	state("merged", "s2")
	send("d6", "closed", "s2", false, true, true) // closed twice

	for kind, want := range map[string]int{"pr_linked": 1, "pr_ready": 1, "pr_pushed": 1, "pr_merged": 1, "pr_closed": 0} {
		if n := timelineCount(t, sc, id, kind); n != want {
			t.Errorf("expected %d %s entries, got %d", want, kind, n)
		}
	}
	if n := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type like 'pr\_%'`, id); n != 4 {
		t.Fatalf("an edit and a second close add nothing, expected 4 pull request entries, got %d", n)
	}
}

func TestPullRequestsThatCannotBeLinkedAreIgnored(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	id, repo := taskID(task), newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	ignored := func(name, delivery string, payload []byte) {
		t.Helper()
		if err := recordPR(sc, viaGateway(), delivery, payload); err != nil {
			t.Errorf("%s: an event that cannot be linked is not an error, got %v", name, err)
		}
		if n := countRows(t, sc, `select count(*) from pull_requests where project_id = (select id from projects where key = $1)`, sc.key); n != 0 {
			t.Errorf("%s: nothing should be linked, got %d pull requests", name, n)
		}
		if n := countRows(t, sc, `select count(*) from processed_events where event_id = $1`, delivery); n != 0 {
			t.Errorf("%s: an ignored delivery must stay unrecorded, so a redelivery can still link", name)
		}
	}
	ignored("no key", "d-nokey", prPayload(repo, 1, "opened", "Fix typo", "fix-typo", "s", false, false, false))
	ignored("a task that does not exist", "d-nosuch", prPayload(repo, 2, "opened", sc.key+"-9999: Ghost", "ghost", "s", false, false, false))
	ignored("another project's key", "d-other", prPayload(repo, 3, "opened", "ZZZ-1: Elsewhere", "zzz-1", "s", false, false, false))
	ignored("closed and never linked", "d-closed", prPayload(repo, 4, "closed", keyOf(task)+": Done", "b", "s", false, true, false))
	ignored("an unknown repository", "d-repo", prPayload("IMG/no-such-repo", 5, "opened", keyOf(task)+": Hi", "b", "s", false, false, false))

	// An edit that adds the key links the pull request that was ignored before.
	if err := recordPR(sc, viaGateway(), "d-edit", prPayload(repo, 1, "edited", keyOf(task)+": Fix typo", "fix-typo", "s", false, false, false)); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if n := prRows(t, sc, id); n != 1 {
		t.Fatalf("expected the edited pull request to link, got %d", n)
	}

	archiveProject(t, sc)
	if err := recordPR(sc, viaGateway(), "d-archived", prPayload(repo, 6, "opened", keyOf(task)+": Late", "b", "s", false, false, false)); err != nil {
		t.Fatalf("an archived project is ignored, not an error: %v", err)
	}
	if n := prRows(t, sc, id); n != 1 {
		t.Fatalf("an archived project is read-only, expected still 1 pull request, got %d", n)
	}
}

func TestAPullRequestStaysWithItsFirstTask(t *testing.T) {
	sc := newScene(t)
	first := newTask(t, sc, nil)
	second := newTask(t, sc, nil)
	repo := newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)

	if err := recordPR(sc, viaGateway(), "d-1", prPayload(repo, 9, "opened", keyOf(first)+": Map", "b", "s1", false, false, false)); err != nil {
		t.Fatal(err)
	}
	if err := recordPR(sc, viaGateway(), "d-2", prPayload(repo, 9, "edited", keyOf(second)+": Map", "b", "s1", false, false, false)); err != nil {
		t.Fatal(err)
	}
	if n := prRows(t, sc, taskID(first)); n != 1 {
		t.Fatalf("the pull request stays with the first task, got %d", n)
	}
	if n := prRows(t, sc, taskID(second)); n != 0 {
		t.Fatalf("the second task must get no pull request, got %d", n)
	}
	if n := timelineCount(t, sc, taskID(second), "pr_linked"); n != 0 {
		t.Fatalf("the second task must get no pr_linked entry, got %d", n)
	}
}

func TestOnlyTheGatewayRecordsGithubEvents(t *testing.T) {
	sc := newScene(t)
	repo := newRepo()
	good := prPayload(repo, 1, "opened", "x", "b", "s", false, false, false)

	for name, ctx := range map[string]context.Context{
		"a mentor": mentorOf(sc.riya), "an admin": adminCtx(sc.admin), "nobody": context.Background(),
	} {
		_, err := sc.srv.RecordGithubEvent(ctx, &trackerpb.RecordGithubEventRequest{DeliveryId: "d", EventName: "pull_request", Payload: good})
		if got := status.Code(err); got != codes.PermissionDenied {
			t.Errorf("%s: expected PermissionDenied, got %v", name, got)
		}
	}

	call := func(delivery, event string, payload []byte) error {
		_, err := sc.srv.RecordGithubEvent(viaGateway(), &trackerpb.RecordGithubEventRequest{DeliveryId: delivery, EventName: event, Payload: payload})
		return err
	}
	wantCode(t, call("", "pull_request", good), codes.InvalidArgument)
	wantCode(t, call(strings.Repeat("d", 101), "pull_request", good), codes.InvalidArgument)
	wantCode(t, call("d", "pull_request", []byte("not json")), codes.InvalidArgument)
	wantCode(t, call("d", "pull_request", []byte(`{"action":"opened"}`)), codes.InvalidArgument)
	for _, event := range []string{"ping", "workflow_run", "pull_request_review", "issues", ""} {
		if err := call("d-"+event, event, []byte("{}")); err != nil {
			t.Errorf("event %q is accepted and ignored, got %v", event, err)
		}
	}
}
