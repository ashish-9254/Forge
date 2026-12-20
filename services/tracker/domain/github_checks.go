package domain

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WorkflowRunEvent is what Tracker reads from a workflow_run webhook.
type WorkflowRunEvent struct {
	Repo        string
	Name        string // the workflow's own name, as GitHub reports it
	Workflow    string // "ci" or "ai_review"; "" for any other workflow
	Status      string // queued, running or done
	Conclusion  string // passed or failed once done; "" while running, and for cancelled or skipped runs
	HeadSHA     string
	RunURL      string
	StartedAt   time.Time // zero when GitHub did not say
	FinishedAt  time.Time // zero until the run is done
	PullNumbers []int     // the pull requests GitHub lists for the run; empty for forks
}

// ParseWorkflowRunEvent reads a workflow_run webhook body. It returns a *ValidationError when
// the body is not one Tracker can use.
func ParseWorkflowRunEvent(payload []byte) (WorkflowRunEvent, error) {
	var raw struct {
		WorkflowRun struct {
			Name         string  `json:"name"`
			HeadSHA      string  `json:"head_sha"`
			Status       string  `json:"status"`
			Conclusion   *string `json:"conclusion"`
			HTMLURL      string  `json:"html_url"`
			RunStartedAt string  `json:"run_started_at"`
			CreatedAt    string  `json:"created_at"`
			UpdatedAt    string  `json:"updated_at"`
			PullRequests []struct {
				Number int `json:"number"`
			} `json:"pull_requests"`
		} `json:"workflow_run"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return WorkflowRunEvent{}, invalid("the workflow_run payload is not valid JSON")
	}
	run := raw.WorkflowRun
	e := WorkflowRunEvent{
		Repo: strings.TrimSpace(raw.Repository.FullName), Name: strings.TrimSpace(run.Name),
		Workflow: WorkflowKind(run.Name), HeadSHA: strings.TrimSpace(run.HeadSHA), RunURL: strings.TrimSpace(run.HTMLURL),
	}
	switch run.Status {
	case "completed":
		e.Status = "done"
	case "in_progress":
		e.Status = "running"
	default: // queued, requested, waiting, pending
		e.Status = "queued"
	}
	if e.Status == "done" {
		conclusion := ""
		if run.Conclusion != nil {
			conclusion = *run.Conclusion
		}
		switch conclusion {
		case "success":
			e.Conclusion = "passed"
		case "failure", "timed_out", "startup_failure":
			e.Conclusion = "failed"
		}
		e.FinishedAt = parseGithubTime(run.UpdatedAt)
	}
	e.StartedAt = parseGithubTime(run.RunStartedAt)
	if e.StartedAt.IsZero() {
		e.StartedAt = parseGithubTime(run.CreatedAt)
	}
	for _, p := range run.PullRequests {
		if p.Number > 0 {
			e.PullNumbers = append(e.PullNumbers, p.Number)
		}
	}
	switch {
	case e.Repo == "":
		return WorkflowRunEvent{}, invalid("the workflow_run payload has no repository")
	case e.Name == "":
		return WorkflowRunEvent{}, invalid("the workflow_run payload has no workflow name")
	case e.HeadSHA == "":
		return WorkflowRunEvent{}, invalid("the workflow_run payload has no head commit")
	}
	return e, nil
}

// WorkflowKind maps a GitHub workflow name to the one Tracker records: "ci" or "ai_review". Any
// other workflow gives "". Case is ignored, and _ counts as -.
func WorkflowKind(name string) string {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-") {
	case "ci":
		return "ci"
	case "ai-review":
		return "ai_review"
	}
	return ""
}

func parseGithubTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// ReviewEvent is what Tracker reads from a pull_request_review webhook.
type ReviewEvent struct {
	Action        string // submitted, edited or dismissed
	Repo          string
	PullNumber    int
	ReviewURL     string
	CommitSHA     string // the commit that was reviewed
	Body          string
	ReviewerIsBot bool // a GitHub bot account, such as the one Actions posts as
}

// ParseReviewEvent reads a pull_request_review webhook body.
func ParseReviewEvent(payload []byte) (ReviewEvent, error) {
	var raw struct {
		Action string `json:"action"`
		Review struct {
			HTMLURL  string `json:"html_url"`
			CommitID string `json:"commit_id"`
			Body     string `json:"body"`
			User     struct {
				Type string `json:"type"`
			} `json:"user"`
		} `json:"review"`
		PullRequest struct {
			Number int `json:"number"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return ReviewEvent{}, invalid("the pull_request_review payload is not valid JSON")
	}
	e := ReviewEvent{
		Action: raw.Action, Repo: strings.TrimSpace(raw.Repository.FullName), PullNumber: raw.PullRequest.Number,
		ReviewURL: strings.TrimSpace(raw.Review.HTMLURL), CommitSHA: strings.TrimSpace(raw.Review.CommitID),
		Body: raw.Review.Body, ReviewerIsBot: raw.Review.User.Type == "Bot",
	}
	switch {
	case e.Repo == "":
		return ReviewEvent{}, invalid("the pull_request_review payload has no repository")
	case e.PullNumber < 1:
		return ReviewEvent{}, invalid("the pull_request_review payload has no pull request number")
	}
	return e, nil
}

// The review job puts this line in the body of the review it posts, so Tracker can tell it from
// a person's review and learn how many inline notes it left.
var reviewMarker = regexp.MustCompile(`(?is)<!--\s*forge-review(?:\s+notes=([0-9]{1,4}))?\s*-->`)

const maxReviewSummaryLength = 4000

// AIReview says whether a review is the AI review, and returns its summary (the body without the
// marker, cut at 4000 characters) and its number of notes. It is the AI review only when it was
// submitted by a bot account and carries the marker, so a person cannot pass one off as it.
func AIReview(e ReviewEvent) (summary string, notes int, ok bool) {
	if e.Action != "submitted" || !e.ReviewerIsBot || e.CommitSHA == "" || e.ReviewURL == "" {
		return "", 0, false
	}
	m := reviewMarker.FindStringSubmatch(e.Body)
	if m == nil {
		return "", 0, false
	}
	if m[1] != "" {
		notes, _ = strconv.Atoi(m[1])
	}
	summary = strings.TrimSpace(reviewMarker.ReplaceAllString(e.Body, ""))
	if runes := []rune(summary); len(runes) > maxReviewSummaryLength {
		summary = string(runes[:maxReviewSummaryLength-1]) + "…"
	}
	return summary, notes, true
}
