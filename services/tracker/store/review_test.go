package store

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestCurrentPullRequestIsTheLatestLiveOne(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has pull requests")
	other := mustTask(t, s, p.ID, "Someone else's")
	add := func(taskID string, number int, state, sha, age string) string {
		t.Helper()
		id := uuid.NewString()
		_, err := s.q.Exec(ctx, `
			insert into pull_requests (id, task_id, project_id, number, url, title, state, head_sha, updated_at)
			values ($1::uuid, $2::uuid, $3::uuid, $4, $5, 'A pull request', $6, $7, now() - $8::interval)`,
			id, taskID, p.ID, number, fmt.Sprintf("https://example.test/pull/%d", number), state, sha, age)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	if _, err := s.CurrentPullRequest(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound with no pull request, got %v", err)
	}
	add(task.ID, 1, "closed", "a", "1 hour")
	add(task.ID, 2, "merged", "a", "1 hour")
	if _, err := s.CurrentPullRequest(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closed and merged pull requests are history, got %v", err)
	}
	add(task.ID, 3, "draft", "a", "3 hours")
	newest := add(task.ID, 4, "open", "b", "1 hour")
	add(other.ID, 5, "open", "z", "0 seconds")

	got, err := s.CurrentPullRequest(ctx, task.ID)
	if err != nil || got.ID != newest || got.Number != 4 || got.State != "open" || got.HeadSHA != "b" || got.TaskID != task.ID {
		t.Fatalf("expected the most recently updated live pull request, got %+v, %v", got, err)
	}
	if _, err := s.q.Exec(ctx, `update pull_requests set state = 'closed' where id = $1::uuid`, newest); err != nil {
		t.Fatal(err)
	}
	got, err = s.CurrentPullRequest(ctx, task.ID)
	if err != nil || got.Number != 3 {
		t.Fatalf("expected the older live pull request, got %+v, %v", got, err)
	}

	before, err := s.HasReviewFor(ctx, got.ID, "a")
	if err != nil || before {
		t.Fatalf("expected no review yet, got %v, %v", before, err)
	}
	_, err = s.q.Exec(ctx, `insert into pr_reviews (id, pull_request_id, head_sha, summary) values ($1::uuid, $2::uuid, 'a', 'fine')`, uuid.NewString(), got.ID)
	if err != nil {
		t.Fatal(err)
	}
	for sha, want := range map[string]bool{"a": true, "b": false} {
		if has, err := s.HasReviewFor(ctx, got.ID, sha); err != nil || has != want {
			t.Fatalf("review for commit %s: expected %v, got %v, %v", sha, want, has, err)
		}
	}
}
