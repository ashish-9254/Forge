package store

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestCiRunsTakeTheAiReviewWorkflowNotTheOldName(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has CI runs")
	pr := uuid.NewString()
	_, err := s.q.Exec(ctx, `
		insert into pull_requests (id, task_id, project_id, number, url, title, state, head_sha)
		values ($1::uuid, $2::uuid, $3::uuid, 1, 'https://example.test/pull/1', 'A pull request', 'open', 'sha')`,
		pr, task.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(workflow string) error {
		_, err := s.q.Exec(ctx, `
			insert into ci_runs (id, pull_request_id, head_sha, workflow, status)
			values ($1::uuid, $2::uuid, 'sha', $3, 'done')`, uuid.NewString(), pr, workflow)
		return err
	}

	for _, workflow := range []string{"ci", "ai_review"} {
		if err := insert(workflow); err != nil {
			t.Fatalf("workflow %s must be accepted: %v", workflow, err)
		}
	}
	// A refused row aborts the transaction, so this has to be the last statement.
	if err := insert("claude_review"); err == nil {
		t.Fatal("the old workflow name must be refused")
	}
}
