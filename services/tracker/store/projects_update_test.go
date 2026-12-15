package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func strp(s string) *string { return &s }

func TestUpdateProjectChangesOnlyWhatIsGiven(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := newProject(newKey())
	p.Description, p.GithubRepo, p.LeadID = "old text", newRepo(), uuid.NewString()
	mustInsert(t, s, p)

	got, err := s.UpdateProject(ctx, p.ID, ProjectUpdate{Name: strp("New name")})

	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "New name" || got.Description != "old text" || got.GithubRepo != p.GithubRepo ||
		got.LeadID != p.LeadID || got.Status != "active" || got.Key != p.Key {
		t.Fatalf("only the name should have changed, got %+v", got)
	}
}

func TestUpdateProjectCanChangeAndClearFields(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := newProject(newKey())
	p.Description, p.GithubRepo = "old text", newRepo()
	mustInsert(t, s, p)
	lead := uuid.NewString()

	got, err := s.UpdateProject(ctx, p.ID, ProjectUpdate{
		Description: strp(""), GithubRepo: strp(""), LeadID: strp(lead), Status: strp("archived"),
	})

	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "" || got.GithubRepo != "" || got.LeadID != lead || got.Status != "archived" || got.Name != "Chakra" {
		t.Fatalf("unexpected result %+v", got)
	}
	read, err := s.FindProject(ctx, p.ID)
	if err != nil || read != got {
		t.Fatalf("what was returned should be what is stored, got %+v, %v", read, err)
	}
}

func TestUpdatingAMissingProjectIsNotFound(t *testing.T) {
	s := testStore(t)

	_, err := s.UpdateProject(context.Background(), uuid.NewString(), ProjectUpdate{Name: strp("x")})

	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestUpdatingToAnotherProjectsRepoIsRefused(t *testing.T) {
	s := testStore(t)
	repo := newRepo()
	first := newProject(newKey())
	first.GithubRepo = repo
	mustInsert(t, s, first)
	second := mustInsert(t, s, newProject(newKey()))

	_, err := s.UpdateProject(context.Background(), second.ID, ProjectUpdate{GithubRepo: strp(repo)})

	if !errors.Is(err, ErrRepoTaken) {
		t.Fatalf("expected ErrRepoTaken, got %v", err)
	}
	// The failed statement leaves this transaction unusable, so the test ends here.
}
