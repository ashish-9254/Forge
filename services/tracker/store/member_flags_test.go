package store

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestOpenTasksOfADeactivatedMemberAreFlaggedOncePerAssignment(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	archived := mustInsert(t, s, newProject(newKey()))
	gone, other := uuid.NewString(), uuid.NewString()
	assign := func(task Task, to string) {
		t.Helper()
		if _, err := s.SetTaskAssignee(ctx, task.ID, to, nil); err != nil {
			t.Fatal(err)
		}
	}
	backlog := mustTask(t, s, p.ID, "Backlog")
	started := mustTask(t, s, p.ID, "Started")
	finished := mustTask(t, s, p.ID, "Finished")
	theirs := mustTask(t, s, p.ID, "Someone else's")
	inArchived := mustTask(t, s, archived.ID, "In an archived project")
	for _, task := range []Task{backlog, started, finished, inArchived} {
		assign(task, gone)
	}
	assign(theirs, other)
	mustExec(t, s, `update tasks set state = 'in_progress' where id = $1::uuid`, started.ID)
	mustExec(t, s, `update tasks set state = 'done' where id = $1::uuid`, finished.ID)
	mustExec(t, s, `update projects set status = 'archived' where id = $1::uuid`, archived.ID)
	flags := func(task Task) int {
		t.Helper()
		var n int
		err := s.q.QueryRow(ctx, `select count(*) from timeline_events where task_id = $1::uuid and type = 'assignee_deactivated'
			and visibility = 'internal' and actor_id is null and data->>'member_id' = $2`, task.ID, gone).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	n, err := s.FlagOpenTasksOfMember(ctx, gone)
	if err != nil || n != 2 {
		t.Fatalf("expected the two open tasks of the active project to be flagged, got %d, %v", n, err)
	}
	for task, want := range map[string]int{backlog.ID: 1, started.ID: 1, finished.ID: 0, theirs.ID: 0, inArchived.ID: 0} {
		var got int
		err := s.q.QueryRow(ctx, `select count(*) from timeline_events where task_id = $1::uuid and type = 'assignee_deactivated'`, task).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("task %s: expected %d flags, got %d, %v", task, want, got, err)
		}
	}
	if n, err := s.FlagOpenTasksOfMember(ctx, gone); err != nil || n != 0 {
		t.Fatalf("flagging again must add nothing, got %d, %v", n, err)
	}

	// Handing a task to the member again starts a new assignment, which is flagged again.
	handoff := Handoff{ID: uuid.NewString(), TaskID: backlog.ID, FromID: uuid.NewString(), ToID: gone}
	if _, err := s.InsertHandoff(ctx, handoff); err != nil {
		t.Fatal(err)
	}
	if n, err := s.FlagOpenTasksOfMember(ctx, gone); err != nil || n != 1 || flags(backlog) != 2 || flags(started) != 1 {
		t.Fatalf("expected only the task handed over again to be flagged anew, got %d, %v", n, err)
	}
}

func TestPlatformCeilingFlagsAndClearsMemberships(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	first := mustInsert(t, s, newProject(newKey()))
	second := mustInsert(t, s, newProject(newKey()))
	member, bystander := uuid.NewString(), uuid.NewString()
	for _, grant := range []struct{ project, who, role string }{
		{first.ID, member, "mentor"}, {second.ID, member, "mentor"}, {second.ID, member, "developer"}, {first.ID, bystander, "mentor"},
	} {
		if err := s.AddProjectMember(ctx, grant.project, grant.who, grant.role); err != nil {
			t.Fatal(err)
		}
	}
	reasons := func(projectID, who string) map[string]string {
		t.Helper()
		members, err := s.ProjectMembers(ctx, projectID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range members {
			if m.MemberID == who {
				out[m.Role] = m.FlagReason
			}
		}
		return out
	}

	flagged, cleared, err := s.ApplyPlatformCeiling(ctx, member, []string{"developer"})
	if err != nil || flagged != 2 || cleared != 0 {
		t.Fatalf("expected the 2 mentor roles flagged, got %d and %d, %v", flagged, cleared, err)
	}
	if got := reasons(first.ID, member); got["mentor"] != "platform roles no longer include mentor" {
		t.Fatalf("unexpected flags %v", got)
	}
	if got := reasons(second.ID, member); got["mentor"] == "" || got["developer"] != "" {
		t.Fatalf("only the mentor role loses its standing, got %v", got)
	}
	if got := reasons(first.ID, bystander); got["mentor"] != "" {
		t.Fatalf("another member must be left alone, got %v", got)
	}
	if flagged, cleared, err := s.ApplyPlatformCeiling(ctx, member, []string{"developer"}); err != nil || flagged != 0 || cleared != 0 {
		t.Fatalf("applying the same roles again changes nothing, got %d and %d, %v", flagged, cleared, err)
	}

	flagged, cleared, err = s.ApplyPlatformCeiling(ctx, member, nil)
	if err != nil || flagged != 1 || cleared != 0 || reasons(second.ID, member)["developer"] != "platform roles no longer include developer" {
		t.Fatalf("with no platform roles the developer role is flagged too, got %d and %d, %v", flagged, cleared, err)
	}
	flagged, cleared, err = s.ApplyPlatformCeiling(ctx, member, []string{"mentor", "developer"})
	if err != nil || flagged != 0 || cleared != 3 || reasons(first.ID, member)["mentor"] != "" || reasons(second.ID, member)["developer"] != "" {
		t.Fatalf("roles that are allowed again are cleared, got %d and %d, %v", flagged, cleared, err)
	}
}
