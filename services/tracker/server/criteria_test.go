package server

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	trackerpb "tracker/gen/go/tracker"
)

func criteriaOf(sc scene, ctx context.Context, task, repo string) (*trackerpb.AcceptanceCriteria, error) {
	return sc.srv.GetAcceptanceCriteria(ctx, &trackerpb.GetAcceptanceCriteriaRequest{Task: task, GithubRepo: repo})
}

func TestMentorsAndAdminsReadAcceptanceCriteria(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.AcceptanceCriteria = "1. The map shows every tile" })
	key := keyOf(task)
	repo := newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)

	got, err := criteriaOf(sc, mentorOf(sc.riya), key, repo)
	if err != nil || got.GetKey() != key || got.GetTitle() != "Draw the map" || got.GetAcceptanceCriteria() != "1. The map shows every tile" {
		t.Fatalf("unexpected result %v, %v", got, err)
	}
	if _, err := criteriaOf(sc, mentorOf(sc.riya), key, "  "+strings.ToUpper(repo)+" "); err != nil {
		t.Fatalf("the repository name ignores case and spaces: %v", err)
	}
	if _, err := criteriaOf(sc, adminCtx(sc.admin), key, repo); err != nil {
		t.Fatalf("an admin may read criteria: %v", err)
	}

	_, err = criteriaOf(sc, developerOf(sc.aman), key, repo)
	wantCode(t, err, codes.PermissionDenied)
	_, err = criteriaOf(sc, mentorOf(sc.sana), key, repo)
	wantCode(t, err, codes.NotFound)
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	_, err = criteriaOf(sc, writeOnly, key, repo)
	wantCode(t, err, codes.PermissionDenied)
	_, err = criteriaOf(sc, mentorOf(sc.riya), key, "")
	wantCode(t, err, codes.InvalidArgument)

	_, wrongRepo := criteriaOf(sc, mentorOf(sc.riya), key, "IMG/some-other-repo")
	_, missing := criteriaOf(sc, mentorOf(sc.riya), sc.key+"-99", repo)
	wantCode(t, wrongRepo, codes.NotFound)
	wantCode(t, missing, codes.NotFound)
	if status.Convert(wrongRepo).Message() != status.Convert(missing).Message() {
		t.Fatal("a wrong repository must look exactly like a missing task")
	}
	execSQL(t, sc, `update projects set github_repo = null where key = $1`, sc.key)
	_, err = criteriaOf(sc, mentorOf(sc.riya), key, repo)
	wantCode(t, err, codes.NotFound) // a project with no repository matches nothing
}

func TestAReviewBotReadsCriteriaAndNothingElse(t *testing.T) {
	bot := botOf("Review bot")
	sc := newScene(t, bot)
	task := newTask(t, sc, func(r *trackerpb.CreateTaskRequest) { r.AcceptanceCriteria = "1. The map shows every tile" })
	key := keyOf(task)
	repo := newRepo()
	execSQL(t, sc, `update projects set github_repo = $2 where key = $1`, sc.key, repo)
	asBot := callerCtx(idOf(bot), []string{"tasks:read"})

	got, err := criteriaOf(sc, asBot, key, repo)
	if err != nil || got.GetAcceptanceCriteria() != "1. The map shows every tile" || got.GetKey() != key {
		t.Fatalf("a bot with tasks:read may read criteria, got %v, %v", got, err)
	}
	_, err = criteriaOf(sc, asBot, key, "IMG/some-other-repo")
	wantCode(t, err, codes.NotFound)
	_, err = criteriaOf(sc, callerCtx(idOf(bot), []string{"tasks:write"}), key, repo)
	wantCode(t, err, codes.PermissionDenied)

	// A bot is never a project member, so nothing else is readable.
	_, err = sc.srv.GetTask(asBot, &trackerpb.GetTaskRequest{Task: key})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.ListComments(asBot, &trackerpb.ListCommentsRequest{Task: key})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.ListTimeline(asBot, &trackerpb.ListTimelineRequest{Task: key})
	wantCode(t, err, codes.NotFound)
}
