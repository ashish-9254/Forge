package server

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

const (
	asMentor    = trackerpb.ProjectRole_PROJECT_ROLE_MENTOR
	asDeveloper = trackerpb.ProjectRole_PROJECT_ROLE_DEVELOPER
	allRoles    = trackerpb.ProjectRole_PROJECT_ROLE_UNSPECIFIED
)

// scene is a project led by Riya, and the people around it.
type scene struct {
	srv                            *Server
	db                             testDB
	admin, riya, kiran, aman, sana *identitypb.Member
	key                            string
}

func newScene(t *testing.T, extra ...*identitypb.Member) scene {
	t.Helper()
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	kiran := person("Kiran", identitypb.Role_ROLE_MENTOR, identitypb.Role_ROLE_DEVELOPER)
	aman := person("Aman", identitypb.Role_ROLE_DEVELOPER)
	sana := person("Sana", identitypb.Role_ROLE_MENTOR)
	everyone := append([]*identitypb.Member{admin, riya, kiran, aman, sana}, extra...)
	srv, db := newServer(t, nil, everyone...)
	key := newKey()
	mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: key, Name: "Chakra", LeadId: idOf(riya)})
	return scene{srv: srv, db: db, admin: admin, riya: riya, kiran: kiran, aman: aman, sana: sana, key: key}
}

func mentorOf(p *identitypb.Member) context.Context    { return callerCtx(idOf(p), nil, "mentor") }
func developerOf(p *identitypb.Member) context.Context { return callerCtx(idOf(p), nil, "developer") }

func addMember(srv *Server, ctx context.Context, project string, p *identitypb.Member, role trackerpb.ProjectRole) (*trackerpb.ProjectMember, error) {
	return srv.AddProjectMember(ctx, &trackerpb.AddProjectMemberRequest{Project: project, MemberId: idOf(p), Role: role})
}

func removeMember(srv *Server, ctx context.Context, project string, p *identitypb.Member, role trackerpb.ProjectRole) error {
	_, err := srv.RemoveProjectMember(ctx, &trackerpb.RemoveProjectMemberRequest{Project: project, MemberId: idOf(p), Role: role})
	return err
}

func mustAdd(t *testing.T, srv *Server, ctx context.Context, project string, p *identitypb.Member, role trackerpb.ProjectRole) *trackerpb.ProjectMember {
	t.Helper()
	got, err := addMember(srv, ctx, project, p, role)
	if err != nil {
		t.Fatalf("add %s: %v", idOf(p), err)
	}
	return got
}

func rolesIn(t *testing.T, db testDB, projectKey string, p *identitypb.Member) []string {
	t.Helper()
	project, err := db.Store().FindProject(context.Background(), projectKey)
	if err != nil {
		t.Fatal(err)
	}
	roles, err := db.Store().ProjectRoles(context.Background(), project.ID, idOf(p))
	if err != nil {
		t.Fatal(err)
	}
	return roles
}

func eventsFor(t *testing.T, db testDB, p *identitypb.Member) []*eventspb.EventEnvelope {
	t.Helper()
	var out []*eventspb.EventEnvelope
	for _, row := range eventsAbout(t, db, idOf(p)) {
		env := &eventspb.EventEnvelope{}
		if err := protojson.Unmarshal([]byte(row.Payload), env); err != nil {
			t.Fatalf("read stored event: %v", err)
		}
		out = append(out, env)
	}
	return out
}

// ---- AddProjectMember ----

func TestAMentorOfTheProjectAddsADeveloper(t *testing.T) {
	sc := newScene(t)

	got := mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)

	if got.GetMember().GetDisplayName() != "Aman" || got.GetRole() != asDeveloper || got.GetAddedAt() == nil {
		t.Fatalf("unexpected result %v", got)
	}
	if roles := rolesIn(t, sc.db, sc.key, sc.aman); !slices.Equal(roles, []string{"developer"}) {
		t.Fatalf("expected the developer role, got %v", roles)
	}
	evs := eventsFor(t, sc.db, sc.aman)
	if len(evs) != 1 || evs[0].GetType() != "project.member_added" {
		t.Fatalf("expected one project.member_added event, got %v", evs)
	}
	added := evs[0].GetProjectMemberAdded()
	if added.GetMemberId() != idOf(sc.aman) || added.GetRole() != "developer" || added.GetProjectId() == "" {
		t.Fatalf("unexpected event payload %v", added)
	}
	if evs[0].GetCorrelationId() != "corr-test" {
		t.Fatal("the event should carry the request's correlation id")
	}
}

func TestAnAdminOutsideTheProjectCanAddMembersToo(t *testing.T) {
	sc := newScene(t)

	mustAdd(t, sc.srv, adminCtx(sc.admin), sc.key, sc.sana, asMentor)

	if roles := rolesIn(t, sc.db, sc.key, sc.sana); !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("expected the mentor role, got %v", roles)
	}
}

func TestOnlyAPersonsFirstRoleCausesAnEvent(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)

	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asDeveloper)
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asMentor) // a second role
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asMentor) // the same role again

	if roles := rolesIn(t, sc.db, sc.key, sc.kiran); !slices.Equal(roles, []string{"developer", "mentor"}) {
		t.Fatalf("expected both roles once each, got %v", roles)
	}
	if evs := eventsFor(t, sc.db, sc.kiran); len(evs) != 1 {
		t.Fatalf("only the first role should produce an event, got %d", len(evs))
	}
}

func TestPlatformRolesLimitWhatCanBeGranted(t *testing.T) {
	bot := person("Triage Agent", identitypb.Role_ROLE_MENTOR)
	bot.Summary.Kind = identitypb.MemberKind_MEMBER_KIND_BOT
	retired := person("Retired", identitypb.Role_ROLE_MENTOR)
	retired.Summary.Active = false
	ghost := person("Ghost", identitypb.Role_ROLE_MENTOR) // Identity does not know this one
	sc := newScene(t, bot, retired)

	cases := []struct {
		name string
		who  *identitypb.Member
		role trackerpb.ProjectRole
	}{
		{"a developer-only member as mentor", sc.aman, asMentor},
		{"a mentor-only member as developer", sc.sana, asDeveloper},
		{"an admin who is not a mentor", sc.admin, asMentor},
		{"a bot", bot, asMentor},
		{"a deactivated member", retired, asMentor},
		{"someone who is not a member", ghost, asMentor},
	}
	for _, c := range cases {
		_, err := addMember(sc.srv, adminCtx(sc.admin), sc.key, c.who, c.role)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", c.name, err)
		}
		if roles := rolesIn(t, sc.db, sc.key, c.who); len(roles) != 0 {
			t.Errorf("%s: nothing should be saved, got %v", c.name, roles)
		}
		if evs := eventsFor(t, sc.db, c.who); len(evs) != 0 {
			t.Errorf("%s: no event should be written, got %d", c.name, len(evs))
		}
	}
}

func TestWhoMayChangeMembers(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)

	_, err := addMember(sc.srv, developerOf(sc.aman), sc.key, sc.sana, asMentor)
	wantCode(t, err, codes.PermissionDenied) // a developer of the project

	_, err = addMember(sc.srv, mentorOf(sc.sana), sc.key, sc.sana, asMentor)
	wantCode(t, err, codes.NotFound) // a mentor of some other project cannot even see this one

	_, err = addMember(sc.srv, callerCtx(idOf(sc.admin), []string{"tasks:write"}, "admin"), sc.key, sc.sana, asMentor)
	wantCode(t, err, codes.PermissionDenied) // a scoped token

	wantCode(t, removeMember(sc.srv, developerOf(sc.aman), sc.key, sc.aman, allRoles), codes.PermissionDenied)

	if roles := rolesIn(t, sc.db, sc.key, sc.sana); len(roles) != 0 {
		t.Fatalf("nothing should have been saved for Sana, got %v", roles)
	}
	if roles := rolesIn(t, sc.db, sc.key, sc.aman); !slices.Equal(roles, []string{"developer"}) {
		t.Fatalf("Aman should still be a developer, got %v", roles)
	}
}

func TestInvalidMemberRequestsAreRejected(t *testing.T) {
	sc := newScene(t)
	admin := adminCtx(sc.admin)
	req := func(project, member string, role trackerpb.ProjectRole) *trackerpb.AddProjectMemberRequest {
		return &trackerpb.AddProjectMemberRequest{Project: project, MemberId: member, Role: role}
	}

	_, err := sc.srv.AddProjectMember(admin, req(sc.key, idOf(sc.aman), allRoles))
	wantCode(t, err, codes.InvalidArgument) // no role
	_, err = sc.srv.AddProjectMember(admin, req(sc.key, "aman", asDeveloper))
	wantCode(t, err, codes.InvalidArgument) // not an id
	_, err = sc.srv.AddProjectMember(admin, req("  ", idOf(sc.aman), asDeveloper))
	wantCode(t, err, codes.InvalidArgument) // no project
	_, err = sc.srv.AddProjectMember(admin, req(newKey(), idOf(sc.aman), asDeveloper))
	wantCode(t, err, codes.NotFound) // no such project
}

func TestIdentityBeingDownStopsAdditionsButNotReads(t *testing.T) {
	sc := newScene(t)
	sc.srv.identity = fakeIdentity{err: status.Error(codes.Unavailable, "connection refused")}

	_, err := addMember(sc.srv, adminCtx(sc.admin), sc.key, sc.aman, asDeveloper)

	wantCode(t, err, codes.Unavailable)
	if roles := rolesIn(t, sc.db, sc.key, sc.aman); len(roles) != 0 {
		t.Fatalf("nothing should be saved, got %v", roles)
	}
	resp, err := sc.srv.ListProjectMembers(adminCtx(sc.admin), &trackerpb.ListProjectMembersRequest{Project: sc.key})
	if err != nil || len(resp.GetMembers()) != 1 {
		t.Fatalf("listing needs no Identity and should still work, got %v, %v", resp, err)
	}
}

func TestArchivedProjectsAreReadOnly(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	_, err := sc.db.outer.Exec(context.Background(), `update projects set status = 'archived' where key = $1`, sc.key)
	if err != nil {
		t.Fatal(err)
	}

	_, err = addMember(sc.srv, adminCtx(sc.admin), sc.key, sc.sana, asMentor)
	wantCode(t, err, codes.FailedPrecondition)
	wantCode(t, removeMember(sc.srv, adminCtx(sc.admin), sc.key, sc.aman, allRoles), codes.FailedPrecondition)

	if roles := rolesIn(t, sc.db, sc.key, sc.aman); !slices.Equal(roles, []string{"developer"}) {
		t.Fatalf("Aman should be unchanged, got %v", roles)
	}
	resp, err := sc.srv.ListProjectMembers(mentorOf(sc.riya), &trackerpb.ListProjectMembersRequest{Project: sc.key})
	if err != nil || len(resp.GetMembers()) != 2 {
		t.Fatalf("an archived project can still be read, got %v, %v", resp, err)
	}
}

// ---- RemoveProjectMember ----

func TestRemovingOneRoleKeepsTheOther(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asDeveloper)
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asMentor)

	if err := removeMember(sc.srv, ctx, sc.key, sc.kiran, asDeveloper); err != nil {
		t.Fatal(err)
	}
	if roles := rolesIn(t, sc.db, sc.key, sc.kiran); !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("only the mentor role should remain, got %v", roles)
	}
	if evs := eventsFor(t, sc.db, sc.kiran); len(evs) != 1 {
		t.Fatalf("losing one of two roles should send nothing, got %d events", len(evs))
	}

	wantCode(t, removeMember(sc.srv, ctx, sc.key, sc.kiran, asDeveloper), codes.NotFound) // already gone

	if err := removeMember(sc.srv, ctx, sc.key, sc.kiran, asMentor); err != nil { // the last role
		t.Fatal(err)
	}
	evs := eventsFor(t, sc.db, sc.kiran)
	if len(evs) != 2 || evs[1].GetType() != "project.member_removed" {
		t.Fatalf("losing the last role should send project.member_removed, got %v", evs)
	}
	removed := evs[1].GetProjectMemberRemoved()
	if removed.GetMemberId() != idOf(sc.kiran) || removed.GetRole() != "mentor" {
		t.Fatalf("unexpected event payload %v", removed)
	}
}

func TestRemovingEveryRoleAtOnce(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asDeveloper)
	mustAdd(t, sc.srv, ctx, sc.key, sc.kiran, asMentor)

	if err := removeMember(sc.srv, ctx, sc.key, sc.kiran, allRoles); err != nil {
		t.Fatal(err)
	}

	if roles := rolesIn(t, sc.db, sc.key, sc.kiran); len(roles) != 0 {
		t.Fatalf("expected no roles left, got %v", roles)
	}
	evs := eventsFor(t, sc.db, sc.kiran)
	if len(evs) != 2 || evs[1].GetType() != "project.member_removed" || evs[1].GetProjectMemberRemoved().GetRole() != "mentor" {
		t.Fatalf("expected added then one removed event, got %v", evs)
	}
}

func TestRemovingSomeoneWhoIsNotAMember(t *testing.T) {
	sc := newScene(t)

	wantCode(t, removeMember(sc.srv, mentorOf(sc.riya), sc.key, sc.aman, allRoles), codes.NotFound)
}

func TestTheLeadAndTheLastMentorCannotBeRemoved(t *testing.T) {
	sc := newScene(t)
	admin := adminCtx(sc.admin)

	// The lead of the scene's project.
	wantCode(t, removeMember(sc.srv, admin, sc.key, sc.riya, allRoles), codes.FailedPrecondition)
	wantCode(t, removeMember(sc.srv, admin, sc.key, sc.riya, asMentor), codes.FailedPrecondition)
	if roles := rolesIn(t, sc.db, sc.key, sc.riya); !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("the lead must stay a mentor, got %v", roles)
	}

	// A lead with two roles may drop the developer role, never the mentor role.
	led := newKey()
	mustCreate(t, admin, sc.srv, &trackerpb.CreateProjectRequest{Key: led, Name: "Kiran leads", LeadId: idOf(sc.kiran)})
	mustAdd(t, sc.srv, admin, led, sc.kiran, asDeveloper)
	if err := removeMember(sc.srv, admin, led, sc.kiran, asDeveloper); err != nil {
		t.Fatalf("the lead may drop the developer role: %v", err)
	}
	mustAdd(t, sc.srv, admin, led, sc.kiran, asDeveloper)
	wantCode(t, removeMember(sc.srv, admin, led, sc.kiran, asMentor), codes.FailedPrecondition)
	wantCode(t, removeMember(sc.srv, admin, led, sc.kiran, allRoles), codes.FailedPrecondition)
	if roles := rolesIn(t, sc.db, led, sc.kiran); !slices.Equal(roles, []string{"developer", "mentor"}) {
		t.Fatalf("both roles should remain, got %v", roles)
	}

	// A project without a lead: its only mentor cannot be removed until there is another.
	solo := newKey()
	mustCreate(t, admin, sc.srv, &trackerpb.CreateProjectRequest{Key: solo, Name: "No lead"})
	mustAdd(t, sc.srv, admin, solo, sc.sana, asMentor)
	wantCode(t, removeMember(sc.srv, admin, solo, sc.sana, asMentor), codes.FailedPrecondition)
	mustAdd(t, sc.srv, admin, solo, sc.riya, asMentor)
	if err := removeMember(sc.srv, admin, solo, sc.sana, asMentor); err != nil {
		t.Fatalf("with a second mentor in place, Sana may go: %v", err)
	}
	wantCode(t, removeMember(sc.srv, admin, solo, sc.riya, asMentor), codes.FailedPrecondition)
}

// ---- ListProjectMembers ----

func TestListProjectMembers(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	_, err := sc.db.outer.Exec(context.Background(), `
		update project_members set flag_reason = 'platform roles changed'
		where member_id = $1::uuid`, idOf(sc.aman))
	if err != nil {
		t.Fatal(err)
	}
	list := func(ctx context.Context) (*trackerpb.ListProjectMembersResponse, error) {
		return sc.srv.ListProjectMembers(ctx, &trackerpb.ListProjectMembersRequest{Project: sc.key})
	}

	for name, ctx := range map[string]context.Context{
		"the lead":           mentorOf(sc.riya),
		"a developer":        developerOf(sc.aman),
		"an admin":           adminCtx(sc.admin),
		"a tasks:read token": callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"),
	} {
		resp, err := list(ctx)
		if err != nil || len(resp.GetMembers()) != 2 {
			t.Errorf("%s: expected two members, got %v, %v", name, resp, err)
			continue
		}
		first, second := resp.GetMembers()[0], resp.GetMembers()[1]
		if first.GetRole() != asMentor || first.GetMember().GetDisplayName() != "Riya" ||
			second.GetRole() != asDeveloper || second.GetMember().GetDisplayName() != "Aman" ||
			second.GetFlagReason() != "platform roles changed" || second.GetAddedAt() == nil {
			t.Errorf("%s: unexpected list %v", name, resp)
		}
	}

	_, err = list(mentorOf(sc.sana))
	wantCode(t, err, codes.NotFound) // not a member of this project
	_, err = list(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"))
	wantCode(t, err, codes.PermissionDenied)
	_, err = sc.srv.ListProjectMembers(adminCtx(sc.admin), &trackerpb.ListProjectMembersRequest{Project: uuid.NewString()})
	wantCode(t, err, codes.NotFound)
}
