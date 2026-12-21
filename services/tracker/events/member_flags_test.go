package events

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	"tracker/store"
)

func rolesEvent(t *testing.T, eventID, memberID string, roles ...identitypb.Role) []byte {
	t.Helper()
	env := &eventspb.EventEnvelope{
		EventId: eventID, Type: "member.roles_changed", Producer: "identity",
		Payload: &eventspb.EventEnvelope_MemberRolesChanged{
			MemberRolesChanged: &eventspb.MemberRolesChanged{MemberId: memberID, Roles: roles, Version: 2},
		},
	}
	b, err := proto.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func eventProject(t *testing.T, db pgx.Tx) store.Project {
	t.Helper()
	key := "E" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", ""))[:6]
	p, err := store.New(db).InsertProject(context.Background(), store.Project{ID: uuid.NewString(), Key: key, Name: "Events test"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func eventTask(t *testing.T, db pgx.Tx, projectID, assignee string) store.Task {
	t.Helper()
	ctx := context.Background()
	st := store.New(db)
	task, err := st.InsertTask(ctx, store.NewTask{
		ID: uuid.NewString(), ProjectID: projectID, Title: "A task", Priority: "medium", Type: "feature", CreatorID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTaskAssignee(ctx, task.ID, assignee, nil); err != nil {
		t.Fatal(err)
	}
	return task
}

func flagCount(t *testing.T, db pgx.Tx, taskID string) int {
	t.Helper()
	var n int
	err := db.QueryRow(context.Background(), `select count(*) from timeline_events where task_id = $1::uuid
		and type = 'assignee_deactivated' and visibility = 'internal' and actor_id is null`, taskID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRolesChangedFlagsMembershipsAboveTheNewCeiling(t *testing.T) {
	h, db := newTestEnv(t)
	ctx := context.Background()
	st := store.New(db)
	p := eventProject(t, db)
	id := uuid.NewString()
	for _, role := range []string{"mentor", "developer"} {
		if err := st.AddProjectMember(ctx, p.ID, id, role); err != nil {
			t.Fatal(err)
		}
	}
	flagOf := func(role string) string {
		t.Helper()
		members, err := st.ProjectMembers(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range members {
			if m.MemberID == id && m.Role == role {
				return m.FlagReason
			}
		}
		t.Fatalf("no %s membership found", role)
		return ""
	}

	lostMentor := uuid.NewString()
	body := rolesEvent(t, lostMentor, id, identitypb.Role_ROLE_DEVELOPER)
	mustHandle(t, h, body)
	if flagOf("mentor") != "platform roles no longer include mentor" || flagOf("developer") != "" {
		t.Fatalf("expected only the mentor role flagged, got %q and %q", flagOf("mentor"), flagOf("developer"))
	}
	if processedCount(t, db, lostMentor) != 1 {
		t.Fatal("the event should be recorded as processed")
	}

	// The same event again must be skipped: clear the flag by hand and replay it.
	if _, err := db.Exec(ctx, `update project_members set flag_reason = null where member_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	mustHandle(t, h, body)
	if flagOf("mentor") != "" {
		t.Fatal("a repeated event must not flag again")
	}

	mustHandle(t, h, rolesEvent(t, uuid.NewString(), id)) // no platform roles left
	if flagOf("mentor") == "" || flagOf("developer") != "platform roles no longer include developer" {
		t.Fatalf("expected both roles flagged, got %q and %q", flagOf("mentor"), flagOf("developer"))
	}
	mustHandle(t, h, rolesEvent(t, uuid.NewString(), id, identitypb.Role_ROLE_MENTOR, identitypb.Role_ROLE_DEVELOPER))
	if flagOf("mentor") != "" || flagOf("developer") != "" {
		t.Fatal("roles that are allowed again must be cleared")
	}
}

func TestDeactivationFlagsTheOpenTasksOfTheMember(t *testing.T) {
	h, db := newTestEnv(t)
	ctx := context.Background()
	id := uuid.NewString()
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.created", member(id, "Aman", 1)))
	p := eventProject(t, db)
	open := eventTask(t, db, p.ID, id)
	finished := eventTask(t, db, p.ID, id)
	if _, err := db.Exec(ctx, `update tasks set state = 'done' where id = $1::uuid`, finished.ID); err != nil {
		t.Fatal(err)
	}

	gone := member(id, "Aman", 2)
	gone.Active = false
	body := memberEvent(t, uuid.NewString(), "member.deactivated", gone)
	mustHandle(t, h, body)
	if flagCount(t, db, open.ID) != 1 || flagCount(t, db, finished.ID) != 0 {
		t.Fatalf("expected only the open task flagged, got %d and %d", flagCount(t, db, open.ID), flagCount(t, db, finished.ID))
	}
	mustHandle(t, h, body)
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.deactivated", gone)) // the same news under a new id
	if flagCount(t, db, open.ID) != 1 {
		t.Fatalf("a repeat must not flag again, got %d", flagCount(t, db, open.ID))
	}
}

func TestDeactivationFlagsEvenWhenTheCacheAlreadyKnewTheMemberWasInactive(t *testing.T) {
	h, db := newTestEnv(t)
	id := uuid.NewString()
	known := member(id, "Aman", 2)
	known.Active = false
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.created", known)) // as if learned from Identity
	p := eventProject(t, db)
	open := eventTask(t, db, p.ID, id)

	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.deactivated", known)) // same version: the cache does not change

	if flagCount(t, db, open.ID) != 1 {
		t.Fatalf("expected the open task flagged anyway, got %d", flagCount(t, db, open.ID))
	}
}

func TestAStaleDeactivationFlagsNothing(t *testing.T) {
	h, db := newTestEnv(t)
	id := uuid.NewString()
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.created", member(id, "Aman", 3))) // active, version 3
	p := eventProject(t, db)
	open := eventTask(t, db, p.ID, id)

	late := member(id, "Aman", 2)
	late.Active = false
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.deactivated", late))

	if flagCount(t, db, open.ID) != 0 {
		t.Fatalf("a deactivation older than the cache must flag nothing, got %d", flagCount(t, db, open.ID))
	}
}

func TestARolesEventThatCannotBeUsedIsRejectedForGood(t *testing.T) {
	h, _ := newTestEnv(t)
	cases := map[string][]byte{
		"no event id":          rolesEvent(t, "", uuid.NewString(), identitypb.Role_ROLE_MENTOR),
		"member id not a uuid": rolesEvent(t, uuid.NewString(), "not-a-uuid", identitypb.Role_ROLE_MENTOR),
	}
	for name, body := range cases {
		if err := h.Handle(context.Background(), body); !errors.Is(err, ErrPermanent) {
			t.Errorf("%s: expected a permanent error, got %v", name, err)
		}
	}
}
