package domain

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const sampleRun = `{
  "action": "completed",
  "workflow_run": {
    "name": "CI", "head_sha": "abc123", "status": "completed", "conclusion": "success",
    "html_url": "https://github.com/IMG/chakra/actions/runs/9",
    "run_started_at": "2026-12-19T10:00:00Z", "updated_at": "2026-12-19T10:05:30Z",
    "pull_requests": [{"number": 4}]
  },
  "repository": {"full_name": "IMG/chakra"}
}`

func runJSON(name, status, conclusion string) []byte {
	c := "null"
	if conclusion != "" {
		c = `"` + conclusion + `"`
	}
	return []byte(`{"workflow_run":{"name":"` + name + `","head_sha":"s","status":"` + status + `","conclusion":` + c +
		`,"html_url":"u","updated_at":"2026-12-19T10:05:30Z"},"repository":{"full_name":"a/b"}}`)
}

func TestAWorkflowRunPayloadIsRead(t *testing.T) {
	got, err := ParseWorkflowRunEvent([]byte(sampleRun))
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != "IMG/chakra" || got.Name != "CI" || got.Workflow != "ci" || got.Status != "done" || got.Conclusion != "passed" ||
		got.HeadSHA != "abc123" || got.RunURL != "https://github.com/IMG/chakra/actions/runs/9" ||
		len(got.PullNumbers) != 1 || got.PullNumbers[0] != 4 {
		t.Fatalf("unexpected event %+v", got)
	}
	started := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if !got.StartedAt.Equal(started) || !got.FinishedAt.Equal(started.Add(5*time.Minute+30*time.Second)) {
		t.Fatalf("unexpected times %v and %v", got.StartedAt, got.FinishedAt)
	}
}

func TestWorkflowRunStatusAndConclusion(t *testing.T) {
	cases := []struct {
		status, conclusion, wantStatus, wantConclusion string
		finished                                       bool
	}{
		{"queued", "", "queued", "", false},
		{"waiting", "", "queued", "", false},
		{"in_progress", "", "running", "", false},
		{"completed", "success", "done", "passed", true},
		{"completed", "failure", "done", "failed", true},
		{"completed", "timed_out", "done", "failed", true},
		{"completed", "startup_failure", "done", "failed", true},
		{"completed", "cancelled", "done", "", true},
		{"completed", "skipped", "done", "", true},
		{"completed", "neutral", "done", "", true},
	}
	for _, c := range cases {
		got, err := ParseWorkflowRunEvent(runJSON("ci", c.status, c.conclusion))
		if err != nil || got.Status != c.wantStatus || got.Conclusion != c.wantConclusion || got.FinishedAt.IsZero() == c.finished {
			t.Errorf("%s/%s: expected %s/%q (finished %v), got %+v, %v", c.status, c.conclusion, c.wantStatus, c.wantConclusion, c.finished, got, err)
		}
	}
}

func TestAWorkflowRunPayloadThatCannotBeUsedIsRefused(t *testing.T) {
	bad := map[string]string{
		"not json":      `nope`,
		"no repository": `{"workflow_run":{"name":"ci","head_sha":"s"}}`,
		"no name":       `{"workflow_run":{"head_sha":"s"},"repository":{"full_name":"a/b"}}`,
		"no commit":     `{"workflow_run":{"name":"ci"},"repository":{"full_name":"a/b"}}`,
	}
	for name, payload := range bad {
		if _, err := ParseWorkflowRunEvent([]byte(payload)); handoffOutcome(err) != "invalid" {
			t.Errorf("%s: expected a validation error, got %v", name, err)
		}
	}
}

func TestWorkflowKind(t *testing.T) {
	cases := map[string]string{
		"ci": "ci", "CI": "ci", " ci ": "ci", "ai-review": "ai_review", "AI-Review": "ai_review", "ai_review": "ai_review",
		"lint": "", "": "", "ci-extra": "",
	}
	for name, want := range cases {
		if got := WorkflowKind(name); got != want {
			t.Errorf("WorkflowKind(%q): expected %q, got %q", name, want, got)
		}
	}
}

func TestAReviewPayloadIsRead(t *testing.T) {
	got, err := ParseReviewEvent([]byte(`{"action":"submitted","review":{"html_url":"https://github.com/IMG/chakra/pull/4#pullrequestreview-1",
		"commit_id":"abc123","body":"Fine.","user":{"type":"Bot"}},"pull_request":{"number":4},"repository":{"full_name":"IMG/chakra"}}`))
	want := ReviewEvent{
		Action: "submitted", Repo: "IMG/chakra", PullNumber: 4, ReviewURL: "https://github.com/IMG/chakra/pull/4#pullrequestreview-1",
		CommitSHA: "abc123", Body: "Fine.", ReviewerIsBot: true,
	}
	if err != nil || got != want {
		t.Fatalf("expected %+v, got %+v, %v", want, got, err)
	}
	for name, payload := range map[string]string{
		"not json": `nope`, "no repository": `{"pull_request":{"number":1}}`, "no number": `{"repository":{"full_name":"a/b"}}`,
	} {
		if _, err := ParseReviewEvent([]byte(payload)); handoffOutcome(err) != "invalid" {
			t.Errorf("%s: expected a validation error, got %v", name, err)
		}
	}
}

func TestAIReview(t *testing.T) {
	good := ReviewEvent{Action: "submitted", ReviewerIsBot: true, CommitSHA: "s", ReviewURL: "u", Body: "Looks fine.\n\n<!-- forge-review notes=3 -->"}
	with := func(change func(*ReviewEvent)) ReviewEvent {
		e := good
		change(&e)
		return e
	}
	summary, notes, ok := AIReview(good)
	if !ok || summary != "Looks fine." || notes != 3 {
		t.Fatalf("expected the review, got %q, %d, %v", summary, notes, ok)
	}
	if _, notes, ok := AIReview(with(func(e *ReviewEvent) { e.Body = "Fine. <!-- forge-review -->" })); !ok || notes != 0 {
		t.Fatalf("a marker without a count means 0 notes, got %d, %v", notes, ok)
	}
	if summary, notes, ok := AIReview(with(func(e *ReviewEvent) { e.Body = "<!--forge-review notes=12-->\nSecond line" })); !ok || notes != 12 || summary != "Second line" {
		t.Fatalf("expected 12 notes and the text, got %q, %d, %v", summary, notes, ok)
	}

	refused := map[string]ReviewEvent{
		"a person":      with(func(e *ReviewEvent) { e.ReviewerIsBot = false }),
		"no marker":     with(func(e *ReviewEvent) { e.Body = "No marker here" }),
		"an edit":       with(func(e *ReviewEvent) { e.Action = "edited" }),
		"a dismissal":   with(func(e *ReviewEvent) { e.Action = "dismissed" }),
		"no commit":     with(func(e *ReviewEvent) { e.CommitSHA = "" }),
		"no review url": with(func(e *ReviewEvent) { e.ReviewURL = "" }),
	}
	for name, e := range refused {
		if _, _, ok := AIReview(e); ok {
			t.Errorf("%s must not count as the AI review", name)
		}
	}

	long, _, ok := AIReview(with(func(e *ReviewEvent) { e.Body = strings.Repeat("a", 5000) + "<!-- forge-review notes=1 -->" }))
	if !ok || utf8.RuneCountInString(long) != 4000 || !strings.HasSuffix(long, "…") {
		t.Fatalf("expected a summary cut to 4000 characters, got %d", utf8.RuneCountInString(long))
	}
}
