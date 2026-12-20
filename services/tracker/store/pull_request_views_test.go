package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestPullRequestsOfATaskAreListedCurrentFirst(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has pull requests")
	other := mustTask(t, s, p.ID, "Someone else's")
	older := linkPullRequest(t, s, p, task, 1, "open", "a")
	newer := linkPullRequest(t, s, p, task, 2, "draft", "b")
	merged := linkPullRequest(t, s, p, task, 3, "merged", "c")
	linkPullRequest(t, s, p, other, 4, "open", "d")
	for pr, age := range map[string]string{older.ID: "2 hours", newer.ID: "1 hour", merged.ID: "0 seconds"} {
		if _, err := s.q.Exec(ctx, `update pull_requests set updated_at = now() - $2::interval where id = $1::uuid`, pr, age); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.PullRequestsOfTask(ctx, task.ID)
	var numbers []int
	for _, pr := range got {
		numbers = append(numbers, pr.Number)
	}
	if err != nil || !slices.Equal(numbers, []int{2, 1, 3}) {
		t.Fatalf("expected live ones first, newest first, then the merged one, got %v, %v", numbers, err)
	}
	if none, err := s.PullRequestsOfTask(ctx, mustTask(t, s, p.ID, "Alone").ID); err != nil || len(none) != 0 {
		t.Fatalf("expected none, got %v, %v", none, err)
	}
}

func TestLatestCiRunsAndReviewsPerPullRequest(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	pr := linkPullRequest(t, s, p, mustTask(t, s, p.ID, "Has checks"), 1, "open", "s2")
	bare := linkPullRequest(t, s, p, mustTask(t, s, p.ID, "Has none"), 2, "open", "s1")
	run := func(sha, workflow, status, started string) {
		t.Helper()
		_, err := s.q.Exec(ctx, `
			insert into ci_runs (id, pull_request_id, head_sha, workflow, status, started_at)
			values ($1::uuid, $2::uuid, $3, $4, $5, $6::timestamptz)`, uuid.NewString(), pr.ID, sha, workflow, status, started)
		if err != nil {
			t.Fatal(err)
		}
	}
	run("s1", "ci", "done", "2026-12-19T10:00:00Z")
	run("s2", "ci", "running", "2026-12-19T11:00:00Z")
	run("s1", "ai_review", "done", "2026-12-19T10:30:00Z")

	runs, err := s.LatestCiRuns(ctx, []string{pr.ID, bare.ID})
	if err != nil || len(runs[pr.ID]) != 2 || len(runs[bare.ID]) != 0 {
		t.Fatalf("expected two runs for the first pull request and none for the other, got %+v, %v", runs, err)
	}
	if ci, ai := runs[pr.ID][0], runs[pr.ID][1]; ci.Workflow != "ci" || ci.HeadSHA != "s2" || ci.Status != "running" || ai.Workflow != "ai_review" || ai.HeadSHA != "s1" {
		t.Fatalf("expected the latest ci run (s2) first, then the ai_review run (s1), got %+v and %+v", ci, ai)
	}
	if empty, err := s.LatestCiRuns(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("expected nothing for no pull requests, got %v, %v", empty, err)
	}

	for i, url := range []string{"https://example.test/r/1", "https://example.test/r/2"} {
		added, err := s.InsertPrReview(ctx, PrReview{ID: uuid.NewString(), PullRequestID: pr.ID, HeadSHA: []string{"s1", "s2"}[i], Summary: url, NotesCount: i, ReviewURL: url})
		if err != nil || !added {
			t.Fatalf("review %d: %v, %v", i, added, err)
		}
	}
	if _, err := s.q.Exec(ctx, `update pr_reviews set created_at = now() + interval '1 hour' where pull_request_id = $1::uuid and head_sha = 's2'`, pr.ID); err != nil {
		t.Fatal(err)
	}
	reviews, err := s.LatestReviews(ctx, []string{pr.ID, bare.ID})
	latest, ok := reviews[pr.ID]
	if err != nil || !ok || latest.HeadSHA != "s2" || latest.NotesCount != 1 || latest.ReviewURL != "https://example.test/r/2" || latest.CreatedAt.IsZero() {
		t.Fatalf("expected the newest review (s2), got %+v, %v", latest, err)
	}
	if _, ok := reviews[bare.ID]; ok {
		t.Fatal("a pull request with no review must be missing from the result")
	}
}
