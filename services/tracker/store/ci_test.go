package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// linkPullRequest adds a pull request to a task and returns it.
func linkPullRequest(t *testing.T, s *Store, p Project, task Task, number int, state, sha string) PullRequest {
	t.Helper()
	pr := PullRequest{
		ID: uuid.NewString(), TaskID: task.ID, ProjectID: p.ID, Number: number, URL: "https://example.test/pull/1",
		Title: "A pull request", State: state, HeadSHA: sha,
	}
	if err := s.InsertPullRequest(context.Background(), pr); err != nil {
		t.Fatal(err)
	}
	return pr
}

func TestCiRunsAreInsertedFoundAndUpdated(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	pr := linkPullRequest(t, s, p, mustTask(t, s, p.ID, "Has runs"), 1, "open", "s1")

	if _, err := s.FindCiRun(ctx, pr.ID, "s1", "ci"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	started := time.Now().UTC().Truncate(time.Microsecond)
	run := CiRun{ID: uuid.NewString(), PullRequestID: pr.ID, HeadSHA: "s1", Workflow: "ci", Status: "running", RunURL: "https://example.test/run/1", StartedAt: started}
	if err := s.InsertCiRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindCiRun(ctx, pr.ID, "s1", "ci")
	if err != nil || got.ID != run.ID || got.Status != "running" || got.Conclusion != "" || got.RunURL != run.RunURL ||
		!got.StartedAt.Equal(started) || !got.FinishedAt.IsZero() {
		t.Fatalf("unexpected run %+v, %v", got, err)
	}

	finished := started.Add(time.Minute)
	run.Status, run.Conclusion, run.FinishedAt, run.StartedAt = "done", "passed", finished, time.Time{}
	if err := s.UpdateCiRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindCiRun(ctx, pr.ID, "s1", "ci")
	if err != nil || got.Status != "done" || got.Conclusion != "passed" || !got.FinishedAt.Equal(finished) || !got.StartedAt.Equal(started) {
		t.Fatalf("expected the update with the start time kept, got %+v, %v", got, err)
	}

	if _, err := s.FindCiRun(ctx, pr.ID, "s2", "ci"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another commit has no run, got %v", err)
	}
	if _, err := s.FindCiRun(ctx, pr.ID, "s1", "ai_review"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another workflow has no run, got %v", err)
	}
	if err := s.UpdateCiRun(ctx, CiRun{ID: uuid.NewString()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestFindPullRequestsForRunMatchesByNumberOrCommit(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	other := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has pull requests")
	linkPullRequest(t, s, p, task, 1, "open", "s1")
	linkPullRequest(t, s, p, task, 2, "closed", "s1")
	linkPullRequest(t, s, p, task, 3, "draft", "s3")
	linkPullRequest(t, s, other, mustTask(t, s, other.ID, "Elsewhere"), 1, "open", "s1")

	numbers := func(list []PullRequest) []int {
		var out []int
		for _, pr := range list {
			out = append(out, pr.Number)
		}
		return out
	}
	byNumber, err := s.FindPullRequestsForRun(ctx, p.ID, []int{3, 1, 99}, "ignored")
	if err != nil || len(byNumber) != 2 || byNumber[0].Number != 1 || byNumber[1].Number != 3 {
		t.Fatalf("expected pull requests 1 and 3, got %v, %v", numbers(byNumber), err)
	}
	byCommit, err := s.FindPullRequestsForRun(ctx, p.ID, nil, "s1")
	if err != nil || len(byCommit) != 1 || byCommit[0].Number != 1 {
		t.Fatalf("expected only the live pull request of this project at s1, got %v, %v", numbers(byCommit), err)
	}
	none, err := s.FindPullRequestsForRun(ctx, p.ID, nil, "unknown")
	if err != nil || len(none) != 0 {
		t.Fatalf("expected none, got %v, %v", numbers(none), err)
	}
}

func TestAReviewIsStoredOncePerUrl(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	pr := linkPullRequest(t, s, p, mustTask(t, s, p.ID, "Has reviews"), 1, "open", "s1")
	review := PrReview{ID: uuid.NewString(), PullRequestID: pr.ID, HeadSHA: "s1", Summary: "Fine", NotesCount: 2, ReviewURL: "https://example.test/r/1"}

	if added, err := s.InsertPrReview(ctx, review); err != nil || !added {
		t.Fatalf("expected the review to be added, got %v, %v", added, err)
	}
	review.ID = uuid.NewString()
	if added, err := s.InsertPrReview(ctx, review); err != nil || added {
		t.Fatalf("the same review URL must not be added twice, got %v, %v", added, err)
	}
	review.ID, review.ReviewURL = uuid.NewString(), "https://example.test/r/2"
	if added, err := s.InsertPrReview(ctx, review); err != nil || !added {
		t.Fatalf("another review must be added, got %v, %v", added, err)
	}
	var n int
	err := s.q.QueryRow(ctx, `select count(*) from pr_reviews where pull_request_id = $1::uuid and notes_count = 2`, pr.ID).Scan(&n)
	if err != nil || n != 2 {
		t.Fatalf("expected 2 stored reviews, got %d, %v", n, err)
	}
	if has, err := s.HasReviewFor(ctx, pr.ID, "s1"); err != nil || !has {
		t.Fatalf("a review of s1 exists, got %v, %v", has, err)
	}
}
