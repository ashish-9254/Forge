package server

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// ---- test setup ----

// testDB runs every "transaction" as a savepoint inside one outer transaction that the test
// rolls back, so nothing stays in the database. A failed savepoint leaves the rest usable.
type testDB struct{ outer pgx.Tx }

func (d testDB) InTx(ctx context.Context, fn func(*store.Store) error) error {
	sp, err := d.outer.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(store.New(sp)); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

func (d testDB) Store() *store.Store { return store.New(d.outer) }

// Needs tracker-db running and migrated (docker compose up -d, then go run . once).
func newTestDB(t *testing.T) testDB {
	t.Helper()
	ctx := context.Background()
	url := os.Getenv("DB_URL")
	if url == "" {
		url = "postgres://forge:forge@localhost:5442/tracker"
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("create pool: %v", err)
	}
	t.Cleanup(pool.Close)
	outer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("cannot reach tracker-db (is docker compose up?): %v", err)
	}
	t.Cleanup(func() { _ = outer.Rollback(ctx) }) // runs before pool.Close
	return testDB{outer: outer}
}

type fakeMembers struct {
	known map[string]*identitypb.MemberSummary
}

func (f fakeMembers) Resolve(_ context.Context, ids []string) (map[string]*identitypb.MemberSummary, error) {
	out := map[string]*identitypb.MemberSummary{}
	for _, id := range ids {
		if m := f.known[id]; m != nil {
			out[id] = m
		}
	}
	return out, nil
}

type fakeIdentity struct {
	members map[string]*identitypb.Member
	err     error
}

func (f fakeIdentity) Member(_ context.Context, id string) (*identitypb.Member, error) {
	if f.err != nil {
		return nil, f.err
	}
	if m := f.members[id]; m != nil {
		return m, nil
	}
	return nil, status.Error(codes.NotFound, "no such member")
}

func person(name string, roles ...identitypb.Role) *identitypb.Member {
	return &identitypb.Member{
		Summary: &identitypb.MemberSummary{
			Id: uuid.NewString(), DisplayName: name, Active: true,
			Kind: identitypb.MemberKind_MEMBER_KIND_HUMAN, Version: 1,
		},
		Roles: roles,
	}
}

func idOf(p *identitypb.Member) string { return p.GetSummary().GetId() }

// newServer builds a Server over the test database, with Identity knowing the given people
// (or failing with identityErr).
func newServer(t *testing.T, identityErr error, people ...*identitypb.Member) (*Server, testDB) {
	t.Helper()
	db := newTestDB(t)
	known := map[string]*identitypb.MemberSummary{}
	full := map[string]*identitypb.Member{}
	for _, p := range people {
		known[idOf(p)] = p.GetSummary()
		full[idOf(p)] = p
	}
	return New(db, fakeMembers{known: known}, fakeIdentity{members: full, err: identityErr}), db
}

func callerCtx(id string, scopes []string, roles ...string) context.Context {
	return auth.WithCaller(context.Background(), auth.Caller{MemberID: id, Roles: roles, Scopes: scopes}, "corr-test")
}

func adminCtx(p *identitypb.Member) context.Context { return callerCtx(idOf(p), nil, "admin") }

func newKey() string {
	return "T" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", ""))[:6]
}

func newRepo() string { return "IMG/test-" + uuid.NewString()[:8] }

func mustCreate(t *testing.T, ctx context.Context, srv *Server, req *trackerpb.CreateProjectRequest) *trackerpb.Project {
	t.Helper()
	p, err := srv.CreateProject(ctx, req)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return p
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("expected %v, got %v (%v)", want, got, err)
	}
}

// eventsAbout returns the pending outbox events whose payload mentions needle, oldest first.
func eventsAbout(t *testing.T, db testDB, needle string) []store.OutboxEvent {
	t.Helper()
	all, err := db.Store().PendingEvents(context.Background(), 10000)
	if err != nil {
		t.Fatal(err)
	}
	var found []store.OutboxEvent
	for _, e := range all {
		if strings.Contains(e.Payload, needle) {
			found = append(found, e)
		}
	}
	return found
}

func notSaved(t *testing.T, db testDB, key string) {
	t.Helper()
	if _, err := db.Store().FindProject(context.Background(), key); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("project %s should not have been saved, got %v", key, err)
	}
}

// ---- CreateProject ----

func TestAdminCreatesAProjectWithALead(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	srv, db := newServer(t, nil, admin, riya)
	key, repo := newKey(), newRepo()

	p := mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{
		Key: "  " + strings.ToLower(key) + " ", Name: "Chakra", Description: "Campus map",
		GithubRepo: repo, LeadId: idOf(riya),
	})

	if p.GetKey() != key || p.GetName() != "Chakra" || p.GetGithubRepo() != repo ||
		p.GetStatus() != trackerpb.ProjectStatus_PROJECT_STATUS_ACTIVE {
		t.Fatalf("unexpected project %v", p)
	}
	if p.GetLead().GetId() != idOf(riya) || p.GetLead().GetDisplayName() != "Riya" {
		t.Fatalf("the lead should come back with a name, got %v", p.GetLead())
	}
	roles, err := db.Store().ProjectRoles(context.Background(), p.GetId(), idOf(riya))
	if err != nil || !slices.Equal(roles, []string{"mentor"}) {
		t.Fatalf("the lead should be a Mentor on the project, got %v, %v", roles, err)
	}
	evs := eventsAbout(t, db, p.GetId())
	if len(evs) != 2 || evs[0].Type != "project.created" || evs[1].Type != "project.member_added" {
		t.Fatalf("expected project.created then project.member_added, got %+v", evs)
	}
	if evs[0].CorrelationID != "corr-test" || evs[1].CorrelationID != "corr-test" {
		t.Fatal("the events should carry the request's correlation id")
	}
}

func TestProjectWithoutALeadHasNoMembersAndOneEvent(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	srv, db := newServer(t, nil, admin)

	p := mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: newKey(), Name: "No lead"})

	if p.GetLead() != nil {
		t.Fatalf("expected no lead, got %v", p.GetLead())
	}
	if evs := eventsAbout(t, db, p.GetId()); len(evs) != 1 || evs[0].Type != "project.created" {
		t.Fatalf("expected one project.created event, got %+v", evs)
	}
}

func TestOnlyAdminsWithANormalLoginCanCreateProjects(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	aman := person("Aman", identitypb.Role_ROLE_DEVELOPER)
	srv, db := newServer(t, nil, admin, riya, aman)
	key := newKey()
	req := &trackerpb.CreateProjectRequest{Key: key, Name: "Chakra"}

	cases := map[string]context.Context{
		"a mentor":                   callerCtx(idOf(riya), nil, "mentor"),
		"a developer":                callerCtx(idOf(aman), nil, "developer"),
		"an admin with a scoped PAT": callerCtx(idOf(admin), []string{"tasks:write"}, "admin"),
	}
	for name, ctx := range cases {
		if _, err := srv.CreateProject(ctx, req); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: expected PermissionDenied, got %v", name, err)
		}
	}
	notSaved(t, db, key)
}

func TestDuplicateKeyOrRepoIsRefusedAndLeavesNothingBehind(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	srv, db := newServer(t, nil, admin, riya)
	ctx := adminCtx(admin)
	key, repo := newKey(), newRepo()
	mustCreate(t, ctx, srv, &trackerpb.CreateProjectRequest{Key: key, Name: "First", GithubRepo: repo, LeadId: idOf(riya)})

	_, err := srv.CreateProject(ctx, &trackerpb.CreateProjectRequest{Key: strings.ToLower(key), Name: "Second"})
	wantCode(t, err, codes.AlreadyExists)

	otherKey := newKey()
	_, err = srv.CreateProject(ctx, &trackerpb.CreateProjectRequest{Key: otherKey, Name: "Third", GithubRepo: repo})
	wantCode(t, err, codes.AlreadyExists)

	notSaved(t, db, otherKey)
	if n := len(eventsAbout(t, db, key)); n != 1 {
		t.Fatalf("the refused attempt must not leave an event; expected 1 project.created for %s, got %d", key, n)
	}
	if n := len(eventsAbout(t, db, otherKey)); n != 0 {
		t.Fatalf("expected no events for %s, got %d", otherKey, n)
	}
}

func TestInvalidRequestsAreRejected(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	srv, _ := newServer(t, nil, admin)

	cases := map[string]*trackerpb.CreateProjectRequest{
		"key too short":           {Key: "C", Name: "X"},
		"key with a dash":         {Key: "CH-K", Name: "X"},
		"key starting with digit": {Key: "1CHK", Name: "X"},
		"no name":                 {Key: newKey(), Name: "  "},
		"repo without an owner":   {Key: newKey(), Name: "X", GithubRepo: "chakra"},
		"lead that is no id":      {Key: newKey(), Name: "X", LeadId: "riya"},
	}
	for name, req := range cases {
		if _, err := srv.CreateProject(adminCtx(admin), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
	}
}

func TestTheLeadMustBeAnActiveMentorWhoIsAPerson(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	developer := person("Dev", identitypb.Role_ROLE_DEVELOPER)
	adminOnly := person("Boss", identitypb.Role_ROLE_ADMIN)
	retired := person("Retired", identitypb.Role_ROLE_MENTOR)
	retired.Summary.Active = false
	bot := person("Triage Agent", identitypb.Role_ROLE_MENTOR)
	bot.Summary.Kind = identitypb.MemberKind_MEMBER_KIND_BOT
	srv, db := newServer(t, nil, admin, developer, adminOnly, retired, bot)

	cases := map[string]string{
		"a developer":                  idOf(developer),
		"an admin who is not a mentor": idOf(adminOnly),
		"a deactivated member":         idOf(retired),
		"a bot":                        idOf(bot),
		"someone who is not a member":  uuid.NewString(),
	}
	for name, lead := range cases {
		key := newKey()
		_, err := srv.CreateProject(adminCtx(admin), &trackerpb.CreateProjectRequest{Key: key, Name: "X", LeadId: lead})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: expected InvalidArgument, got %v", name, err)
		}
		notSaved(t, db, key)
	}
}

func TestIdentityBeingDownMeansOnlyTheLeadCannotBeChecked(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	srv, db := newServer(t, status.Error(codes.Unavailable, "connection refused"), admin, riya)
	key := newKey()

	_, err := srv.CreateProject(adminCtx(admin), &trackerpb.CreateProjectRequest{Key: key, Name: "X", LeadId: idOf(riya)})

	wantCode(t, err, codes.Unavailable)
	notSaved(t, db, key)
	// A project with no lead needs nothing from Identity, so it still works.
	mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: newKey(), Name: "No lead"})
}

// ---- GetProject ----

func TestProjectVisibility(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	aman := person("Aman", identitypb.Role_ROLE_DEVELOPER)
	srv, _ := newServer(t, nil, admin, riya, aman)
	key := newKey()
	p := mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: key, Name: "Chakra", LeadId: idOf(riya)})
	get := func(ctx context.Context, ref string) (*trackerpb.Project, error) {
		return srv.GetProject(ctx, &trackerpb.GetProjectRequest{Project: ref})
	}

	// An admin and a member can read it, by key in any case or by id.
	readers := map[string]context.Context{
		"the admin": adminCtx(admin),
		"the lead":  callerCtx(idOf(riya), nil, "mentor"),
	}
	for _, ref := range []string{key, strings.ToLower(key), p.GetId()} {
		for who, ctx := range readers {
			got, err := get(ctx, ref)
			if err != nil || got.GetId() != p.GetId() || got.GetLead().GetDisplayName() != "Riya" {
				t.Errorf("%s reading %q: got %v, %v", who, ref, got, err)
			}
		}
	}

	// Someone outside the project gets exactly the answer a missing project gives.
	_, errOutsider := get(callerCtx(idOf(aman), nil, "developer"), key)
	_, errMissing := get(adminCtx(admin), newKey())
	wantCode(t, errOutsider, codes.NotFound)
	wantCode(t, errMissing, codes.NotFound)
	if status.Convert(errOutsider).Message() != status.Convert(errMissing).Message() {
		t.Fatal("a project you cannot see must look exactly like one that does not exist")
	}

	// A scoped token needs tasks:read.
	_, err := get(callerCtx(idOf(riya), []string{"tasks:write"}, "mentor"), key)
	wantCode(t, err, codes.PermissionDenied)
	if _, err := get(callerCtx(idOf(riya), []string{"tasks:read"}, "mentor"), key); err != nil {
		t.Fatalf("a token with tasks:read should be allowed: %v", err)
	}

	_, err = get(adminCtx(admin), "  ")
	wantCode(t, err, codes.InvalidArgument)
}

func TestAnUnresolvableLeadStillShowsItsId(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	srv, db := newServer(t, nil, admin, riya)
	key := newKey()
	mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: key, Name: "Chakra", LeadId: idOf(riya)})
	srv.members = fakeMembers{known: map[string]*identitypb.MemberSummary{}} // nothing cached, Identity unreachable
	_ = db

	got, err := srv.GetProject(adminCtx(admin), &trackerpb.GetProjectRequest{Project: key})

	if err != nil {
		t.Fatalf("an unresolvable lead must not make the call fail: %v", err)
	}
	if got.GetLead().GetId() != idOf(riya) || got.GetLead().GetDisplayName() != "" {
		t.Fatalf("expected the lead's id with no name, got %v", got.GetLead())
	}
}

// ---- ListProjects ----

func TestListProjectsShowsOnlyWhatTheCallerMaySee(t *testing.T) {
	admin := person("Admin", identitypb.Role_ROLE_ADMIN)
	riya := person("Riya", identitypb.Role_ROLE_MENTOR)
	aman := person("Aman", identitypb.Role_ROLE_DEVELOPER)
	srv, db := newServer(t, nil, admin, riya, aman)
	p := mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: newKey(), Name: "Led by Riya", LeadId: idOf(riya)})
	q := mustCreate(t, adminCtx(admin), srv, &trackerpb.CreateProjectRequest{Key: newKey(), Name: "Nobody's"})
	if _, err := db.outer.Exec(context.Background(), `update projects set status = 'archived' where id = $1::uuid`, q.GetId()); err != nil {
		t.Fatal(err)
	}
	list := func(ctx context.Context, st trackerpb.ProjectStatus) []string {
		t.Helper()
		resp, err := srv.ListProjects(ctx, &trackerpb.ListProjectsRequest{Status: st})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var ids []string
		for _, pr := range resp.GetProjects() {
			ids = append(ids, pr.GetId())
		}
		return ids
	}
	any := trackerpb.ProjectStatus_PROJECT_STATUS_UNSPECIFIED
	riyaCtx := callerCtx(idOf(riya), nil, "mentor")

	if got := list(adminCtx(admin), any); !slices.Contains(got, p.GetId()) || !slices.Contains(got, q.GetId()) {
		t.Error("an admin should see every project")
	}
	if got := list(riyaCtx, any); !slices.Contains(got, p.GetId()) || slices.Contains(got, q.GetId()) {
		t.Error("the lead should see their project and not the other")
	}
	if got := list(callerCtx(idOf(aman), nil, "developer"), any); slices.Contains(got, p.GetId()) || slices.Contains(got, q.GetId()) {
		t.Error("someone outside both projects should see neither")
	}
	active := list(adminCtx(admin), trackerpb.ProjectStatus_PROJECT_STATUS_ACTIVE)
	if !slices.Contains(active, p.GetId()) || slices.Contains(active, q.GetId()) {
		t.Error("the active filter should keep only the active project")
	}
	archived := list(adminCtx(admin), trackerpb.ProjectStatus_PROJECT_STATUS_ARCHIVED)
	if !slices.Contains(archived, q.GetId()) || slices.Contains(archived, p.GetId()) {
		t.Error("the archived filter should keep only the archived project")
	}

	_, err := srv.ListProjects(callerCtx(idOf(riya), []string{"tasks:write"}, "mentor"), &trackerpb.ListProjectsRequest{})
	wantCode(t, err, codes.PermissionDenied)
}
