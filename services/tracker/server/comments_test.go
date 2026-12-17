package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

const (
	visPublic   = trackerpb.Visibility_VISIBILITY_PUBLIC
	visInternal = trackerpb.Visibility_VISIBILITY_INTERNAL
)

func commentOn(sc scene, ctx context.Context, task, body string, vis trackerpb.Visibility, mentions ...*identitypb.Member) (*trackerpb.Comment, error) {
	var ids []string
	for _, m := range mentions {
		ids = append(ids, idOf(m))
	}
	return sc.srv.AddComment(ctx, &trackerpb.AddCommentRequest{Task: task, BodyMd: body, Visibility: vis, MentionedMemberIds: ids})
}

func mustCommentOn(t *testing.T, sc scene, ctx context.Context, task, body string, vis trackerpb.Visibility, mentions ...*identitypb.Member) *trackerpb.Comment {
	t.Helper()
	c, err := commentOn(sc, ctx, task, body, vis, mentions...)
	if err != nil {
		t.Fatalf("comment: %v", err)
	}
	return c
}

func commentsOf(sc scene, ctx context.Context, task string, size int32, token string) (*trackerpb.ListCommentsResponse, error) {
	return sc.srv.ListComments(ctx, &trackerpb.ListCommentsRequest{Task: task, PageSize: size, PageToken: token})
}

func commentBodies(resp *trackerpb.ListCommentsResponse) []string {
	var out []string
	for _, c := range resp.GetComments() {
		out = append(out, c.GetBodyMd())
	}
	return out
}

func commentCount(t *testing.T, sc scene, taskID string) int {
	t.Helper()
	return countRows(t, sc, `select count(*) from comments where task_id = $1::uuid`, taskID)
}

func TestAMemberCommentsPubliclyAndTheTimelineLinksToIt(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)
	body := "First look at the tiles " + id[:8]

	got, err := commentOn(sc, developerOf(sc.aman), keyOf(task), "  "+body+"  ", visPublic, sc.riya, sc.riya)
	if err != nil {
		t.Fatalf("comment: %v", err)
	}
	if got.GetId() == "" || got.GetTaskId() != id || got.GetBodyMd() != body || got.GetAuthor().GetDisplayName() != "Aman" ||
		got.GetVisibility() != visPublic || got.GetCreatedAt() == nil || got.GetEditedAt() != nil || got.GetDeleted() ||
		len(got.GetMentions()) != 1 || got.GetMentions()[0].GetDisplayName() != "Riya" {
		t.Fatalf("unexpected comment %v", got)
	}
	if n := countRows(t, sc, `select count(*) from comment_mentions where comment_id = $1::uuid`, got.GetId()); n != 1 {
		t.Fatalf("a person mentioned twice counts once, got %d mention rows", n)
	}
	link := "/tasks/" + keyOf(task) + "#comment-" + got.GetId()
	linked := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'comment_added'
		and comment_id = $2::uuid and visibility = 'public' and link_url = $3`, id, got.GetId(), link)
	if linked != 1 {
		t.Fatalf("expected one comment_added entry linking to %s", link)
	}
	if leaked := eventsAbout(t, sc.db, body); len(leaked) != 0 {
		t.Fatal("comment text must never appear in an event")
	}
}

func TestInternalCommentsAreForMentorsAndAdminsOnly(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asMentor)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)

	_, err := commentOn(sc, developerOf(sc.aman), keyOf(task), "secret", visInternal)
	wantCode(t, err, codes.PermissionDenied)
	if n := commentCount(t, sc, id); n != 0 {
		t.Fatalf("a refused comment must leave nothing behind, found %d", n)
	}
	if n := timelineCount(t, sc, id, "comment_added"); n != 0 {
		t.Fatalf("a refused comment must leave no timeline entry, found %d", n)
	}

	writers := map[string]context.Context{
		"the project mentor":                  mentorOf(sc.riya),
		"an admin":                            adminCtx(sc.admin),
		"someone who is mentor and developer": mentorOf(sc.kiran),
	}
	for name, ctx := range writers {
		if _, err := commentOn(sc, ctx, keyOf(task), "note from "+name, visInternal); err != nil {
			t.Errorf("%s may write internal comments: %v", name, err)
		}
	}
	internalEntries := countRows(t, sc, `select count(*) from timeline_events where task_id = $1::uuid and type = 'comment_added' and visibility = 'internal'`, id)
	if internalEntries != 3 {
		t.Fatalf("an internal comment makes an internal timeline entry, expected 3, got %d", internalEntries)
	}
	asDev, err := timelineOf(sc, developerOf(sc.aman), keyOf(task), 0, "")
	if err != nil || !slices.Equal(timelineTypes(asDev), []string{"created"}) {
		t.Fatalf("a developer must not see internal entries, got %v, %v", timelineTypes(asDev), err)
	}
	asMentorView, err := timelineOf(sc, mentorOf(sc.riya), keyOf(task), 0, "")
	if err != nil || len(asMentorView.GetEvents()) != 4 {
		t.Fatalf("a mentor sees all 4 entries, got %v, %v", timelineTypes(asMentorView), err)
	}
}

func TestMentionsAreCheckedAgainstTheProject(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asMentor)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)

	_, err := commentOn(sc, mentorOf(sc.riya), keyOf(task), "hi", visPublic, sc.sana) // not a member
	wantCode(t, err, codes.InvalidArgument)
	_, err = commentOn(sc, mentorOf(sc.riya), keyOf(task), "hi", visInternal, sc.aman) // a developer in an internal comment
	wantCode(t, err, codes.InvalidArgument)
	_, err = sc.srv.AddComment(mentorOf(sc.riya), &trackerpb.AddCommentRequest{
		Task: keyOf(task), BodyMd: "hi", Visibility: visPublic, MentionedMemberIds: []string{"nope"},
	})
	wantCode(t, err, codes.InvalidArgument)
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, uuid.NewString())
	}
	_, err = sc.srv.AddComment(mentorOf(sc.riya), &trackerpb.AddCommentRequest{
		Task: keyOf(task), BodyMd: "hi", Visibility: visPublic, MentionedMemberIds: many,
	})
	wantCode(t, err, codes.InvalidArgument)
	if n := commentCount(t, sc, id); n != 0 {
		t.Fatalf("refused comments must leave nothing behind, found %d", n)
	}

	got := mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "for the mentors", visInternal, sc.kiran) // mentor and developer counts as a mentor
	if len(got.GetMentions()) != 1 || got.GetMentions()[0].GetDisplayName() != "Kiran" {
		t.Fatalf("unexpected mentions %v", got.GetMentions())
	}
	got = mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "for everyone", visPublic, sc.aman, sc.kiran)
	if len(got.GetMentions()) != 2 {
		t.Fatalf("expected 2 mentions, got %v", got.GetMentions())
	}
}

func TestCommentInputAndAccessAreChecked(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	id := taskID(task)

	for name, body := range map[string]string{"empty": "", "blank": "  \n ", "too long": strings.Repeat("a", 10001)} {
		_, err := commentOn(sc, developerOf(sc.aman), keyOf(task), body, visPublic)
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("%s body: expected InvalidArgument, got %v", name, got)
		}
	}
	_, err := commentOn(sc, developerOf(sc.aman), keyOf(task), "no visibility", trackerpb.Visibility_VISIBILITY_UNSPECIFIED)
	wantCode(t, err, codes.InvalidArgument)
	_, err = commentOn(sc, mentorOf(sc.sana), keyOf(task), "from outside", visPublic)
	wantCode(t, err, codes.NotFound)
	readOnly := callerCtx(idOf(sc.aman), []string{"tasks:read"}, "developer")
	_, err = commentOn(sc, readOnly, keyOf(task), "read-only", visPublic)
	wantCode(t, err, codes.PermissionDenied)
	_, err = commentOn(sc, context.Background(), keyOf(task), "anonymous", visPublic)
	wantCode(t, err, codes.Unauthenticated)
	if n := commentCount(t, sc, id); n != 0 {
		t.Fatalf("refused comments must leave nothing behind, found %d", n)
	}
	if _, err := commentOn(sc, developerOf(sc.aman), keyOf(task), strings.Repeat("é", 10000), visPublic); err != nil {
		t.Fatalf("10000 characters should fit: %v", err)
	}
}

func TestOnlyTheAuthorEditsAndTheAuthorOrAnAdminDeletes(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.kiran, asMentor)
	task := newTask(t, sc, nil)
	id := taskID(task)
	c := mustCommentOn(t, sc, developerOf(sc.aman), keyOf(task), "First draft", visPublic, sc.riya)

	_, err := sc.srv.EditComment(mentorOf(sc.riya), &trackerpb.EditCommentRequest{Id: c.GetId(), BodyMd: "hijacked"})
	wantCode(t, err, codes.PermissionDenied)
	_, err = sc.srv.EditComment(adminCtx(sc.admin), &trackerpb.EditCommentRequest{Id: c.GetId(), BodyMd: "hijacked"})
	wantCode(t, err, codes.PermissionDenied) // an admin may delete, not rewrite

	edited, err := sc.srv.EditComment(developerOf(sc.aman), &trackerpb.EditCommentRequest{
		Id: c.GetId(), BodyMd: " Better ", MentionedMemberIds: []string{idOf(sc.kiran)},
	})
	if err != nil {
		t.Fatalf("the author edits: %v", err)
	}
	if edited.GetBodyMd() != "Better" || edited.GetEditedAt() == nil || edited.GetVisibility() != visPublic ||
		len(edited.GetMentions()) != 1 || edited.GetMentions()[0].GetDisplayName() != "Kiran" {
		t.Fatalf("unexpected edit %v", edited)
	}

	_, err = sc.srv.DeleteComment(mentorOf(sc.riya), &trackerpb.DeleteCommentRequest{Id: c.GetId()})
	wantCode(t, err, codes.PermissionDenied) // a mentor may not delete another person's comment
	if _, err := sc.srv.DeleteComment(adminCtx(sc.admin), &trackerpb.DeleteCommentRequest{Id: c.GetId()}); err != nil {
		t.Fatalf("an admin deletes any comment: %v", err)
	}
	listed, err := commentsOf(sc, developerOf(sc.aman), keyOf(task), 0, "")
	if err != nil || len(listed.GetComments()) != 1 {
		t.Fatalf("a deleted comment still shows, got %v, %v", listed, err)
	}
	if d := listed.GetComments()[0]; !d.GetDeleted() || d.GetBodyMd() != "" || len(d.GetMentions()) != 0 || d.GetAuthor().GetDisplayName() != "Aman" {
		t.Fatalf("expected a blank deleted comment by Aman, got %v", d)
	}
	_, err = sc.srv.EditComment(developerOf(sc.aman), &trackerpb.EditCommentRequest{Id: c.GetId(), BodyMd: "revived"})
	wantCode(t, err, codes.FailedPrecondition)
	if _, err := sc.srv.DeleteComment(adminCtx(sc.admin), &trackerpb.DeleteCommentRequest{Id: c.GetId()}); err != nil {
		t.Fatalf("deleting twice changes nothing: %v", err)
	}

	own := mustCommentOn(t, sc, developerOf(sc.aman), keyOf(task), "Mine to remove", visPublic)
	if _, err := sc.srv.DeleteComment(developerOf(sc.aman), &trackerpb.DeleteCommentRequest{Id: own.GetId()}); err != nil {
		t.Fatalf("the author deletes: %v", err)
	}
	if n := countRows(t, sc, `select count(*) from comments where task_id = $1::uuid and deleted_at is not null and body_md = ''`, id); n != 2 {
		t.Fatalf("expected 2 blanked comments, got %d", n)
	}
	if n := countRows(t, sc, `select count(*) from comment_mentions where comment_id = $1::uuid`, c.GetId()); n != 0 {
		t.Fatalf("a deleted comment mentions nobody, got %d rows", n)
	}
}

func TestHiddenCommentsLookLikeMissingOnes(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	secret := mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "mentors only", visInternal)
	open := mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "for the project", visPublic)

	_, hiddenEdit := sc.srv.EditComment(developerOf(sc.aman), &trackerpb.EditCommentRequest{Id: secret.GetId(), BodyMd: "x"})
	_, hiddenDelete := sc.srv.DeleteComment(developerOf(sc.aman), &trackerpb.DeleteCommentRequest{Id: secret.GetId()})
	_, outsiderEdit := sc.srv.EditComment(mentorOf(sc.sana), &trackerpb.EditCommentRequest{Id: open.GetId(), BodyMd: "x"})
	_, missing := sc.srv.DeleteComment(adminCtx(sc.admin), &trackerpb.DeleteCommentRequest{Id: uuid.NewString()})
	for name, err := range map[string]error{"an internal comment": hiddenEdit, "an internal comment on delete": hiddenDelete, "a comment of another project": outsiderEdit} {
		if status.Code(err) != codes.NotFound || status.Convert(err).Message() != status.Convert(missing).Message() {
			t.Errorf("%s must look exactly like a missing one, got %v", name, err)
		}
	}
	wantCode(t, missing, codes.NotFound)
	_, err := sc.srv.EditComment(mentorOf(sc.riya), &trackerpb.EditCommentRequest{Id: "nope", BodyMd: "x"})
	wantCode(t, err, codes.InvalidArgument)
}

func TestListCommentsHidesInternalOnesAndPages(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	mustCommentOn(t, sc, developerOf(sc.aman), keyOf(task), "p1", visPublic)
	mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "i1", visInternal)
	mustCommentOn(t, sc, mentorOf(sc.riya), keyOf(task), "p2", visPublic)

	asDev, err := commentsOf(sc, developerOf(sc.aman), keyOf(task), 0, "")
	if err != nil || !slices.Equal(commentBodies(asDev), []string{"p1", "p2"}) {
		t.Fatalf("a developer sees public comments only, got %v, %v", commentBodies(asDev), err)
	}
	asMentor, err := commentsOf(sc, mentorOf(sc.riya), keyOf(task), 0, "")
	if err != nil || !slices.Equal(commentBodies(asMentor), []string{"p1", "i1", "p2"}) {
		t.Fatalf("a mentor sees every comment in order, got %v, %v", commentBodies(asMentor), err)
	}

	var got []string
	token := ""
	for pages := 0; pages < 10; pages++ {
		resp, err := commentsOf(sc, mentorOf(sc.riya), keyOf(task), 2, token)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		got = append(got, commentBodies(resp)...)
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	if !slices.Equal(got, []string{"p1", "i1", "p2"}) {
		t.Fatalf("expected every comment once across the pages, got %v", got)
	}

	_, err = commentsOf(sc, mentorOf(sc.riya), keyOf(task), 0, "not-a-token")
	wantCode(t, err, codes.InvalidArgument)
	_, err = commentsOf(sc, mentorOf(sc.riya), keyOf(task), -1, "")
	wantCode(t, err, codes.InvalidArgument)
	_, err = commentsOf(sc, mentorOf(sc.sana), keyOf(task), 0, "")
	wantCode(t, err, codes.NotFound)
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	_, err = commentsOf(sc, writeOnly, keyOf(task), 0, "")
	wantCode(t, err, codes.PermissionDenied)
}

func TestCommentsNeedNoIdentityAndStopOnArchivedProjects(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	c, err := commentOn(sc, developerOf(sc.aman), keyOf(task), "Written while Identity is down", visPublic, sc.riya)
	if err != nil {
		t.Fatalf("a comment must not need Identity: %v", err)
	}
	archiveProject(t, sc)
	_, err = commentOn(sc, developerOf(sc.aman), keyOf(task), "too late", visPublic)
	wantCode(t, err, codes.FailedPrecondition)
	_, err = sc.srv.EditComment(developerOf(sc.aman), &trackerpb.EditCommentRequest{Id: c.GetId(), BodyMd: "edited"})
	wantCode(t, err, codes.FailedPrecondition)
	_, err = sc.srv.DeleteComment(developerOf(sc.aman), &trackerpb.DeleteCommentRequest{Id: c.GetId()})
	wantCode(t, err, codes.FailedPrecondition)

	listed, err := commentsOf(sc, developerOf(sc.aman), keyOf(task), 0, "")
	if err != nil || len(listed.GetComments()) != 1 || listed.GetComments()[0].GetDeleted() {
		t.Fatalf("an archived project can still be read, and nothing was changed, got %v, %v", listed, err)
	}
}
