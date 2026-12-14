package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func newKey() string {
	return "T" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", ""))[:6]
}

func newRepo() string { return "IMG/test-" + uuid.NewString()[:8] }

func newProject(key string) Project {
	return Project{ID: uuid.NewString(), Key: key, Name: "Chakra"}
}

func mustInsert(t *testing.T, s *Store, p Project) Project {
	t.Helper()
	saved, err := s.InsertProject(context.Background(), p)
	if err != nil {
		t.Fatalf("insert project: %v", err)
	}
	return saved
}

func projectIDs(list []Project) []string {
	var ids []string
	for _, p := range list {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestProjectRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	key := newKey()
	p := newProject(key)
	p.Description = "Campus map"
	p.GithubRepo = newRepo()
	p.LeadID = uuid.NewString()

	saved := mustInsert(t, s, p)
	if saved.Status != "active" || saved.CreatedAt.IsZero() || saved.UpdatedAt.IsZero() {
		t.Fatalf("the database should set status and times, got %+v", saved)
	}

	byID, err := s.FindProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	byKey, err := s.FindProject(ctx, "  "+strings.ToLower(key)+" ")
	if err != nil {
		t.Fatalf("a key in any case should be found: %v", err)
	}
	for _, got := range []Project{byID, byKey} {
		if got.ID != p.ID || got.Key != key || got.Name != "Chakra" || got.Description != "Campus map" ||
			got.GithubRepo != p.GithubRepo || got.LeadID != p.LeadID || got.Status != "active" {
			t.Fatalf("read back a different project: %+v", got)
		}
	}

	bare := mustInsert(t, s, newProject(newKey()))
	got, err := s.FindProject(ctx, bare.ID)
	if err != nil || got.Description != "" || got.GithubRepo != "" || got.LeadID != "" {
		t.Fatalf("optional fields should read back empty, got %+v, %v", got, err)
	}
}

func TestMissingProjectIsNotFound(t *testing.T) {
	s := testStore(t)

	for _, ref := range []string{uuid.NewString(), newKey(), ""} {
		if _, err := s.FindProject(context.Background(), ref); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: expected ErrNotFound, got %v", ref, err)
		}
	}
}

func TestDuplicateKeyIsRefused(t *testing.T) {
	s := testStore(t)
	key := newKey()
	mustInsert(t, s, newProject(key))

	_, err := s.InsertProject(context.Background(), newProject(key))

	if !errors.Is(err, ErrKeyTaken) {
		t.Fatalf("expected ErrKeyTaken, got %v", err)
	}
	// The failed statement leaves this transaction unusable, so the test ends here.
}

func TestDuplicateRepoIsRefused(t *testing.T) {
	s := testStore(t)
	repo := newRepo()
	first := newProject(newKey())
	first.GithubRepo = repo
	mustInsert(t, s, first)
	second := newProject(newKey())
	second.GithubRepo = repo

	_, err := s.InsertProject(context.Background(), second)

	if !errors.Is(err, ErrRepoTaken) {
		t.Fatalf("expected ErrRepoTaken, got %v", err)
	}
}

func TestListProjectsByMembershipAndStatus(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	riya := uuid.NewString()
	mine := mustInsert(t, s, newProject(newKey()))
	other := mustInsert(t, s, newProject(newKey()))
	if err := s.AddProjectMember(ctx, mine.ID, riya, "mentor"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.q.Exec(ctx, `update projects set status = 'archived' where id = $1::uuid`, other.ID); err != nil {
		t.Fatal(err)
	}
	list := func(member string, all bool, status string) []string {
		t.Helper()
		projects, err := s.ListProjects(ctx, member, all, status)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		return projectIDs(projects)
	}

	if all := list("", true, ""); !slices.Contains(all, mine.ID) || !slices.Contains(all, other.ID) {
		t.Fatal("an admin listing should include every project")
	}
	if got := list(riya, false, ""); !slices.Contains(got, mine.ID) || slices.Contains(got, other.ID) {
		t.Fatal("a member should see only the projects they belong to")
	}
	if got := list(uuid.NewString(), false, ""); slices.Contains(got, mine.ID) || slices.Contains(got, other.ID) {
		t.Fatal("someone who belongs nowhere should see neither project")
	}
	if got := list("", true, "archived"); !slices.Contains(got, other.ID) || slices.Contains(got, mine.ID) {
		t.Fatal("the archived filter should keep only archived projects")
	}
	if got := list("", true, "active"); !slices.Contains(got, mine.ID) || slices.Contains(got, other.ID) {
		t.Fatal("the active filter should keep only active projects")
	}
}

func TestProjectRoles(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	member := uuid.NewString()

	for _, role := range []string{"mentor", "developer", "mentor"} { // the repeat must be harmless
		if err := s.AddProjectMember(ctx, p.ID, member, role); err != nil {
			t.Fatalf("add %s: %v", role, err)
		}
	}

	roles, err := s.ProjectRoles(ctx, p.ID, member)
	if err != nil || !slices.Equal(roles, []string{"developer", "mentor"}) {
		t.Fatalf("expected both roles once each, got %v, %v", roles, err)
	}
	none, err := s.ProjectRoles(ctx, p.ID, uuid.NewString())
	if err != nil || len(none) != 0 {
		t.Fatalf("a stranger should hold no roles, got %v, %v", none, err)
	}
}
