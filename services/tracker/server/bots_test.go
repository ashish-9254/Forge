package server

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"

	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

func botScene(t *testing.T) (scene, *identitypb.Member, context.Context, string) {
	t.Helper()
	bot := person("Triage")
	bot.Summary.Kind = identitypb.MemberKind_MEMBER_KIND_BOT
	sc := newScene(t, bot)
	task := newTask(t, sc, nil)
	ctx := callerCtx(idOf(bot), []string{"tasks:read", "tasks:write", "agents:log"})
	return sc, bot, ctx, task.GetSummary().GetKey()
}

func TestAnAgentReadsProjectsItIsNotAMemberOf(t *testing.T) {
	sc, _, bot, task := botScene(t)

	if _, err := getTask(sc, bot, task); err != nil {
		t.Fatal(err)
	}
	if got := listTasks(t, sc, bot, &trackerpb.ListTasksRequest{Project: sc.key}); len(got.GetTasks()) != 1 {
		t.Fatalf("expected the task, got %d", len(got.GetTasks()))
	}
	projects, err := sc.srv.ListProjects(bot, &trackerpb.ListProjectsRequest{})
	if err != nil || len(projects.GetProjects()) == 0 {
		t.Fatalf("expected projects, got %v (%v)", projects, err)
	}
	// A person with a scoped token and no roles is still an outsider.
	stranger := callerCtx(idOf(sc.sana), []string{"tasks:read"})
	_, err = getTask(sc, stranger, task)
	wantCode(t, err, codes.NotFound)
}

func TestAnAgentCommentsPubliclyButOnlyTriageWritesInternally(t *testing.T) {
	sc, triage, bot, task := botScene(t)
	public := trackerpb.Visibility_VISIBILITY_PUBLIC
	hidden := trackerpb.Visibility_VISIBILITY_INTERNAL

	mustCommentOn(t, sc, bot, task, "a nudge", public)
	_, err := commentOn(sc, bot, task, "a suggestion", hidden)
	wantCode(t, err, codes.PermissionDenied)

	sc.srv.SetTriageBot(idOf(triage))
	mustCommentOn(t, sc, bot, task, "a suggestion", hidden)
	seen, err := commentsOf(sc, bot, task, 0, "")
	if err != nil || len(seen.GetComments()) != 1 {
		t.Fatalf("an agent must not read internal comments: %v (%v)", commentBodies(seen), err)
	}
}

func TestAnAgentStillCannotChangeATask(t *testing.T) {
	sc, _, bot, task := botScene(t)
	title := "changed"

	_, err := sc.srv.UpdateTask(bot, &trackerpb.UpdateTaskRequest{Task: task, Title: &title})

	wantCode(t, err, codes.NotFound)
}

func TestOnlyAPersonsScopedTokenIsMarkedAsMCP(t *testing.T) {
	sc := newScene(t)
	key := newTask(t, sc, nil).GetSummary().GetKey()
	viaPAT := callerCtx(idOf(sc.riya), []string{"tasks:read", "tasks:write"}, "mentor")
	mustCommentOn(t, sc, viaPAT, key, "from mcp", trackerpb.Visibility_VISIBILITY_PUBLIC)

	got, err := sc.srv.ListTimeline(mentorOf(sc.riya), &trackerpb.ListTimelineRequest{Task: key})
	if err != nil {
		t.Fatal(err)
	}
	events := got.GetEvents()
	if via := events[0].GetData().AsMap()["via"]; via != nil {
		t.Fatalf("a login token was marked: %v", via)
	}
	if via := events[len(events)-1].GetData().AsMap()["via"]; via != "mcp" {
		t.Fatalf("expected via=mcp, got %v", via)
	}
}
