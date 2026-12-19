package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestFindProjectByRepoIgnoresCase(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	repo := "IMG/Chakra-" + uuid.NewString()
	p := newProject(newKey())
	p.GithubRepo = repo
	saved := mustInsert(t, s, p)

	for _, asked := range []string{repo, "  img/chakra-" + uuid.NewString()[:0] + repo[len("IMG/Chakra-"):] + " "} {
		got, err := s.FindProjectByRepo(ctx, asked)
		if err != nil || got.ID != saved.ID {
			t.Fatalf("repo %q: expected the project, got %+v, %v", asked, got, err)
		}
	}
	if _, err := s.FindProjectByRepo(ctx, "IMG/no-such-repo"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestAPullRequestIsLinkedFoundAndUpdated(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has a pull request")

	if _, err := s.FindPullRequest(ctx, p.ID, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	pr := PullRequest{
		ID: uuid.NewString(), TaskID: task.ID, ProjectID: p.ID, Number: 7, URL: "https://example.test/pull/7",
		Title: "CHK-1: Draw the map", Branch: "chk-1-map", State: "draft", HeadSHA: "sha-1",
	}
	if err := s.InsertPullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindPullRequest(ctx, p.ID, 7)
	if err != nil || got != pr {
		t.Fatalf("expected %+v, got %+v, %v", pr, got, err)
	}

	pr.Title, pr.Branch, pr.State, pr.HeadSHA = "CHK-1: Draw the whole map", "", "ready", "sha-2"
	if err := s.UpdatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindPullRequest(ctx, p.ID, 7)
	if err != nil || got != pr || got.TaskID != task.ID {
		t.Fatalf("expected the update to be saved, with the same task, got %+v, %v", got, err)
	}
	if err := s.UpdatePullRequest(ctx, PullRequest{ID: uuid.NewString()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
