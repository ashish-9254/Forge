package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestACommentIsSavedEditedAndSoftDeleted(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Discussed")
	author, a, b := uuid.NewString(), uuid.NewString(), uuid.NewString()

	saved, err := s.InsertComment(ctx, Comment{ID: uuid.NewString(), TaskID: task.ID, AuthorID: author, Body: "Looks **good**", Visibility: "public"}, []string{a, b})
	if err != nil || saved.CreatedAt.IsZero() {
		t.Fatalf("unexpected result %+v, %v", saved, err)
	}
	found, err := s.FindComment(ctx, saved.ID)
	if err != nil || found.Body != "Looks **good**" || found.AuthorID != author || found.Visibility != "public" ||
		found.EditedAt != nil || found.Deleted() {
		t.Fatalf("unexpected comment %+v, %v", found, err)
	}
	if m, err := s.CommentMentions(ctx, []string{saved.ID}); err != nil || len(m[saved.ID]) != 2 {
		t.Fatalf("expected 2 mentions, got %v, %v", m, err)
	}

	edited, err := s.UpdateComment(ctx, saved.ID, "Looks better", []string{b})
	if err != nil || edited.Body != "Looks better" || edited.EditedAt == nil || edited.Deleted() {
		t.Fatalf("unexpected edit %+v, %v", edited, err)
	}
	if m, _ := s.CommentMentions(ctx, []string{saved.ID}); !slices.Equal(m[saved.ID], []string{b}) {
		t.Fatalf("the mentions should have been replaced, got %v", m)
	}

	if err := s.SoftDeleteComment(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	gone, err := s.FindComment(ctx, saved.ID)
	if err != nil || gone.Body != "" || !gone.Deleted() || gone.AuthorID != author {
		t.Fatalf("expected a blank deleted comment, got %+v, %v", gone, err)
	}
	if m, _ := s.CommentMentions(ctx, []string{saved.ID}); len(m[saved.ID]) != 0 {
		t.Fatalf("a deleted comment mentions nobody, got %v", m)
	}
	if _, err := s.UpdateComment(ctx, saved.ID, "revived", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted comment cannot be edited, got %v", err)
	}
	if _, err := s.FindComment(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := s.SoftDeleteComment(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestListCommentsHidesInternalOnesAndPages(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Discussed")
	other := mustTask(t, s, p.ID, "Elsewhere")
	author := uuid.NewString()
	add := func(taskID, body, visibility string) {
		t.Helper()
		c := Comment{ID: uuid.NewString(), TaskID: taskID, AuthorID: author, Body: body, Visibility: visibility}
		if _, err := s.InsertComment(ctx, c, nil); err != nil {
			t.Fatal(err)
		}
	}
	add(task.ID, "first", "public")
	add(task.ID, "secret", "internal")
	add(task.ID, "third", "public")
	add(other.ID, "not mine", "public")
	bodies := func(list []Comment) []string {
		var out []string
		for _, c := range list {
			out = append(out, c.Body)
		}
		return out
	}

	all, err := s.ListComments(ctx, CommentFilter{TaskID: task.ID, Internal: true, Limit: 10})
	if err != nil || !slices.Equal(bodies(all), []string{"first", "secret", "third"}) {
		t.Fatalf("expected this task's comments in order, got %v, %v", bodies(all), err)
	}
	public, err := s.ListComments(ctx, CommentFilter{TaskID: task.ID, Limit: 10})
	if err != nil || !slices.Equal(bodies(public), []string{"first", "third"}) {
		t.Fatalf("internal comments must be left out, got %v, %v", bodies(public), err)
	}
	page, err := s.ListComments(ctx, CommentFilter{TaskID: task.ID, Internal: true, Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("expected a page of 2, got %v, %v", bodies(page), err)
	}
	cursor := &TimelineCursor{At: page[1].CreatedAt, ID: page[1].ID}
	rest, err := s.ListComments(ctx, CommentFilter{TaskID: task.ID, Internal: true, After: cursor, Limit: 10})
	if err != nil || !slices.Equal(bodies(rest), []string{"third"}) {
		t.Fatalf("expected the rest after the cursor, got %v, %v", bodies(rest), err)
	}
}

func TestMemberRolesOfAProject(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	both, dev, nobody := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, grant := range [][2]string{{both, "mentor"}, {both, "developer"}, {dev, "developer"}} {
		if err := s.AddProjectMember(ctx, p.ID, grant[0], grant[1]); err != nil {
			t.Fatal(err)
		}
	}
	roles, err := s.MemberRoles(ctx, p.ID, []string{both, dev, nobody})
	if err != nil || !slices.Equal(roles[both], []string{"developer", "mentor"}) ||
		!slices.Equal(roles[dev], []string{"developer"}) || len(roles[nobody]) != 0 {
		t.Fatalf("unexpected roles %v, %v", roles, err)
	}
}
