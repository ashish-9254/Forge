package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	eventspb "tracker/gen/go/events"
	trackerpb "tracker/gen/go/tracker"
)

const (
	activeStatus   = trackerpb.ProjectStatus_PROJECT_STATUS_ACTIVE
	archivedStatus = trackerpb.ProjectStatus_PROJECT_STATUS_ARCHIVED
)

func strPtr(s string) *string { return &s }

func statusPtr(s trackerpb.ProjectStatus) *trackerpb.ProjectStatus { return &s }

func currentProject(t *testing.T, sc scene) *trackerpb.Project {
	t.Helper()
	p, err := sc.srv.GetProject(adminCtx(sc.admin), &trackerpb.GetProjectRequest{Project: sc.key})
	if err != nil {
		t.Fatalf("read project: %v", err)
	}
	return p
}

func mustUpdate(t *testing.T, sc scene, req *trackerpb.UpdateProjectRequest) *trackerpb.Project {
	t.Helper()
	req.Project = sc.key
	p, err := sc.srv.UpdateProject(adminCtx(sc.admin), req)
	if err != nil {
		t.Fatalf("update project: %v", err)
	}
	return p
}

func updatedEvents(t *testing.T, db testDB, projectID string) []*eventspb.ProjectUpdated {
	t.Helper()
	var out []*eventspb.ProjectUpdated
	for _, row := range eventsAbout(t, db, projectID) {
		if row.Type != "project.updated" {
			continue
		}
		env := &eventspb.EventEnvelope{}
		if err := protojson.Unmarshal([]byte(row.Payload), env); err != nil {
			t.Fatalf("read stored event: %v", err)
		}
		out = append(out, env.GetProjectUpdated())
	}
	return out
}

func TestAnAdminEditsAProject(t *testing.T) {
	sc := newScene(t)
	repo := newRepo()

	got, err := sc.srv.UpdateProject(adminCtx(sc.admin), &trackerpb.UpdateProjectRequest{
		Project: strings.ToLower(sc.key), Name: strPtr("  Chakra Maps "),
		Description: strPtr("Campus map"), GithubRepo: strPtr(repo),
	})

	if err != nil {
		t.Fatal(err)
	}
	if got.GetKey() != sc.key || got.GetName() != "Chakra Maps" || got.GetDescription() != "Campus map" ||
		got.GetGithubRepo() != repo || got.GetStatus() != activeStatus || got.GetLead().GetId() != idOf(sc.riya) {
		t.Fatalf("unexpected project %v", got)
	}
	updates := updatedEvents(t, sc.db, got.GetId())
	if len(updates) != 1 || updates[0].GetName() != "Chakra Maps" || updates[0].GetKey() != sc.key || updates[0].GetStatus() != "active" {
		t.Fatalf("expected one project.updated event with the new name, got %v", updates)
	}
	for _, row := range eventsAbout(t, sc.db, got.GetId()) {
		if row.CorrelationID != "corr-test" {
			t.Fatalf("every event should carry the request's correlation id, got %+v", row)
		}
	}
}

func TestOnlyANameOrStatusChangeSendsAnEvent(t *testing.T) {
	sc := newScene(t)
	id := currentProject(t, sc).GetId()
	count := func() int { return len(updatedEvents(t, sc.db, id)) }

	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Description: strPtr("Only a description")})
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{GithubRepo: strPtr(newRepo())})
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Name: strPtr("Chakra")}) // the name it already has
	if count() != 0 {
		t.Fatalf("no event is needed for those changes, got %d", count())
	}

	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Name: strPtr("Renamed")})
	if count() != 1 {
		t.Fatalf("a rename should send one event, got %d", count())
	}
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Status: statusPtr(archivedStatus)})
	updates := updatedEvents(t, sc.db, id)
	if len(updates) != 2 || updates[1].GetStatus() != "archived" {
		t.Fatalf("archiving should send an event with the new status, got %v", updates)
	}
}

func TestClearingOptionalFields(t *testing.T) {
	sc := newScene(t)
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Description: strPtr("text"), GithubRepo: strPtr(newRepo())})

	got := mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Description: strPtr(""), GithubRepo: strPtr("")})

	if got.GetDescription() != "" || got.GetGithubRepo() != "" || got.GetName() != "Chakra" {
		t.Fatalf("expected a cleared description and repository, got %v", got)
	}
}

func TestArchivedProjectsOnlyAcceptReactivation(t *testing.T) {
	sc := newScene(t)
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Status: statusPtr(archivedStatus)})

	_, err := sc.srv.UpdateProject(adminCtx(sc.admin), &trackerpb.UpdateProjectRequest{Project: sc.key, Name: strPtr("Renamed")})
	wantCode(t, err, codes.FailedPrecondition)
	if currentProject(t, sc).GetName() != "Chakra" {
		t.Fatal("the refused edit must not change anything")
	}
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Status: statusPtr(archivedStatus)}) // already archived: nothing to do

	got := mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Status: statusPtr(activeStatus), Name: strPtr("Back again")})

	if got.GetStatus() != activeStatus || got.GetName() != "Back again" {
		t.Fatalf("reactivating together with a rename should work, got %v", got)
	}
}

func TestOnlyAdminsWithANormalLoginMayEdit(t *testing.T) {
	sc := newScene(t)
	req := &trackerpb.UpdateProjectRequest{Project: sc.key, Name: strPtr("Hijacked")}

	for name, ctx := range map[string]context.Context{
		"the project's lead":           mentorOf(sc.riya),
		"a developer":                  developerOf(sc.aman),
		"an admin with a scoped token": callerCtx(idOf(sc.admin), []string{"tasks:write"}, "admin"),
	} {
		if _, err := sc.srv.UpdateProject(ctx, req); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: expected PermissionDenied, got %v", name, err)
		}
	}
	if currentProject(t, sc).GetName() != "Chakra" {
		t.Fatal("nothing should have changed")
	}
}

func TestInvalidUpdateRequestsAreRejected(t *testing.T) {
	sc := newScene(t)
	admin := adminCtx(sc.admin)
	unspecified := statusPtr(trackerpb.ProjectStatus_PROJECT_STATUS_UNSPECIFIED)

	cases := map[string]struct {
		req  *trackerpb.UpdateProjectRequest
		code codes.Code
	}{
		"no project":            {&trackerpb.UpdateProjectRequest{Project: "  "}, codes.InvalidArgument},
		"a project that is not": {&trackerpb.UpdateProjectRequest{Project: newKey(), Name: strPtr("x")}, codes.NotFound},
		"an unspecified status": {&trackerpb.UpdateProjectRequest{Project: sc.key, Status: unspecified}, codes.InvalidArgument},
		"an empty name":         {&trackerpb.UpdateProjectRequest{Project: sc.key, Name: strPtr("  ")}, codes.InvalidArgument},
		"a name too long":       {&trackerpb.UpdateProjectRequest{Project: sc.key, Name: strPtr(strings.Repeat("x", 101))}, codes.InvalidArgument},
		"a bad repository":      {&trackerpb.UpdateProjectRequest{Project: sc.key, GithubRepo: strPtr("chakra")}, codes.InvalidArgument},
		"a lead that is no id":  {&trackerpb.UpdateProjectRequest{Project: sc.key, LeadId: strPtr("riya")}, codes.InvalidArgument},
	}
	for name, c := range cases {
		if _, err := sc.srv.UpdateProject(admin, c.req); status.Code(err) != c.code {
			t.Errorf("%s: expected %v, got %v", name, c.code, err)
		}
	}
}

func TestADuplicateRepositoryIsRefusedAndNothingChanges(t *testing.T) {
	sc := newScene(t)
	repo := newRepo()
	mustCreate(t, adminCtx(sc.admin), sc.srv, &trackerpb.CreateProjectRequest{Key: newKey(), Name: "Other", GithubRepo: repo})

	_, err := sc.srv.UpdateProject(adminCtx(sc.admin), &trackerpb.UpdateProjectRequest{
		Project: sc.key, Name: strPtr("Renamed"), GithubRepo: strPtr(repo),
	})

	wantCode(t, err, codes.AlreadyExists)
	if got := currentProject(t, sc); got.GetName() != "Chakra" || got.GetGithubRepo() != "" {
		t.Fatalf("the refused edit must not change anything, got %v", got)
	}
	if n := len(updatedEvents(t, sc.db, currentProject(t, sc).GetId())); n != 0 {
		t.Fatalf("the refused edit must not leave an event, got %d", n)
	}
}

// ---- changing the lead ----

func TestANewLeadBecomesAMentorOfTheProject(t *testing.T) {
	sc := newScene(t)

	got := mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{LeadId: strPtr(idOf(sc.sana))})

	if got.GetLead().GetId() != idOf(sc.sana) || got.GetLead().GetDisplayName() != "Sana" {
		t.Fatalf("expected Sana to lead, got %v", got.GetLead())
	}
	if roles := rolesIn(t, sc.db, sc.key, sc.sana); !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("the new lead should be a mentor of the project, got %v", roles)
	}
	if roles := rolesIn(t, sc.db, sc.key, sc.riya); !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("the old lead should stay a mentor, got %v", roles)
	}
	if evs := eventsFor(t, sc.db, sc.sana); len(evs) != 1 || evs[0].GetType() != "project.member_added" {
		t.Fatalf("a first role should send project.member_added, got %v", evs)
	}
	if n := len(updatedEvents(t, sc.db, got.GetId())); n != 0 {
		t.Fatalf("changing only the lead needs no project.updated event, got %d", n)
	}
}

func TestANewLeadWhoAlreadyHasARoleGetsNoSecondEvent(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, adminCtx(sc.admin), sc.key, sc.kiran, asDeveloper)

	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{LeadId: strPtr(idOf(sc.kiran))})

	if roles := rolesIn(t, sc.db, sc.key, sc.kiran); !slices.Equal(roles, []string{"developer", "mentor"}) {
		t.Fatalf("Kiran should now hold both roles, got %v", roles)
	}
	if evs := eventsFor(t, sc.db, sc.kiran); len(evs) != 1 {
		t.Fatalf("only the first role is announced, got %d events", len(evs))
	}
}

func TestTheNewLeadMustBeAMentorAndTheLeadCannotBeCleared(t *testing.T) {
	sc := newScene(t)
	admin := adminCtx(sc.admin)

	for name, lead := range map[string]string{
		"a developer":                  idOf(sc.aman),
		"an admin who is not a mentor": idOf(sc.admin),
		"someone who is not a member":  "00000000-0000-4000-8000-000000000001",
		"nobody (clearing the lead)":   "",
	} {
		_, err := sc.srv.UpdateProject(admin, &trackerpb.UpdateProjectRequest{Project: sc.key, LeadId: strPtr(lead)})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
	}
	if got := currentProject(t, sc); got.GetLead().GetId() != idOf(sc.riya) {
		t.Fatalf("the lead should be unchanged, got %v", got.GetLead())
	}
	// Naming the current lead again changes nothing and is fine.
	mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{LeadId: strPtr(idOf(sc.riya))})
}

func TestAProjectWithoutALeadCanGetOne(t *testing.T) {
	sc := newScene(t)
	key := newKey()
	mustCreate(t, adminCtx(sc.admin), sc.srv, &trackerpb.CreateProjectRequest{Key: key, Name: "No lead yet"})

	got, err := sc.srv.UpdateProject(adminCtx(sc.admin), &trackerpb.UpdateProjectRequest{Project: key, LeadId: strPtr(idOf(sc.sana))})

	if err != nil || got.GetLead().GetId() != idOf(sc.sana) {
		t.Fatalf("expected Sana to become the lead, got %v, %v", got.GetLead(), err)
	}
}

func TestIdentityBeingDownOnlyBlocksLeadChanges(t *testing.T) {
	sc := newScene(t)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	_, err := sc.srv.UpdateProject(adminCtx(sc.admin), &trackerpb.UpdateProjectRequest{
		Project: sc.key, Name: strPtr("Renamed"), LeadId: strPtr(idOf(sc.sana)),
	})

	wantCode(t, err, codes.Unavailable)
	if got := currentProject(t, sc); got.GetName() != "Chakra" || got.GetLead().GetId() != idOf(sc.riya) {
		t.Fatalf("nothing should be saved when the lead cannot be checked, got %v", got)
	}
	if got := mustUpdate(t, sc, &trackerpb.UpdateProjectRequest{Name: strPtr("Renamed")}); got.GetName() != "Renamed" {
		t.Fatalf("an edit that needs no Identity should still work, got %v", got)
	}
}
