package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestLockProject(t *testing.T) {
	s := testStore(t)
	p := mustInsert(t, s, newProject(newKey()))

	if err := s.LockProject(context.Background(), p.ID); err != nil {
		t.Fatalf("locking an existing project should work: %v", err)
	}
	if err := s.LockProject(context.Background(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for a missing project, got %v", err)
	}
}

func TestProjectMembersAreListedMentorsFirst(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	a, b := uuid.NewString(), uuid.NewString()
	for _, m := range []struct{ id, role string }{{a, "developer"}, {b, "mentor"}, {a, "mentor"}} {
		if err := s.AddProjectMember(ctx, p.ID, m.id, m.role); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := s.ProjectMembers(ctx, p.ID)

	if err != nil || len(rows) != 3 {
		t.Fatalf("expected three role rows, got %+v, %v", rows, err)
	}
	if rows[0].Role != "mentor" || rows[1].Role != "mentor" || rows[2].Role != "developer" {
		t.Fatalf("mentors should come first, got %+v", rows)
	}
	if rows[2].MemberID != a || rows[2].FlagReason != "" || rows[2].AddedAt.IsZero() {
		t.Fatalf("unexpected developer row %+v", rows[2])
	}

	_, err = s.q.Exec(ctx, `update project_members set flag_reason = 'roles changed'
		where project_id = $1::uuid and member_id = $2::uuid and role = 'developer'`, p.ID, a)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = s.ProjectMembers(ctx, p.ID)
	if err != nil || rows[2].FlagReason != "roles changed" {
		t.Fatalf("the flag reason should be read back, got %+v, %v", rows, err)
	}
}

func TestRemoveProjectRoles(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	member := uuid.NewString()
	for _, role := range []string{"mentor", "developer"} {
		if err := s.AddProjectMember(ctx, p.ID, member, role); err != nil {
			t.Fatal(err)
		}
	}
	roles := func() []string {
		t.Helper()
		got, err := s.ProjectRoles(ctx, p.ID, member)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if err := s.RemoveProjectRoles(ctx, p.ID, member, []string{"developer"}); err != nil {
		t.Fatal(err)
	}
	if got := roles(); !slices.Equal(got, []string{"mentor"}) {
		t.Fatalf("only the mentor role should remain, got %v", got)
	}
	if err := s.RemoveProjectRoles(ctx, p.ID, member, []string{}); err != nil || len(roles()) != 1 {
		t.Fatal("removing no roles should change nothing")
	}
	if err := s.RemoveProjectRoles(ctx, p.ID, member, []string{"mentor"}); err != nil || len(roles()) != 0 {
		t.Fatalf("expected no roles left, got %v, %v", roles(), err)
	}
}
