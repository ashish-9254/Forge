package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxApprovalNoteLength = 2000

// CleanApprovalNote trims the optional approval note and checks it. Line breaks are allowed.
func CleanApprovalNote(raw string) (string, error) {
	note := strings.TrimSpace(raw)
	if utf8.RuneCountInString(note) > maxApprovalNoteLength {
		return "", invalid("the approval note can be at most %d characters", maxApprovalNoteLength)
	}
	control := func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }
	if strings.ContainsFunc(note, control) {
		return "", invalid("the approval note cannot contain control characters")
	}
	return note, nil
}

// SubmitInput is what the rules for submitting a task for review need to know.
type SubmitInput struct {
	State              string
	AcceptanceCriteria string
	HasRepo            bool // the project has a GitHub repository set
	HasCurrentPR       bool // the task has a draft, open or ready pull request
}

// CheckSubmitForReview: only the assignee, only from In Progress, and only with acceptance
// criteria, a repository and a pull request. It returns a *PermissionError or a *RuleError.
func CheckSubmitForReview(in SubmitInput, a Actor) error {
	switch {
	case !a.IsAssignee:
		return denied("only the assignee can submit a task for review")
	case in.State == "in_review":
		return blocked("the task is already in review; request a re-review after a new push")
	case in.State != "in_progress":
		return blocked("only a task in progress can be submitted for review")
	case strings.TrimSpace(in.AcceptanceCriteria) == "":
		return blocked("the task needs acceptance criteria before it can be submitted for review")
	case !in.HasRepo:
		return blocked("the project has no GitHub repository set")
	case !in.HasCurrentPR:
		return blocked("link a pull request to the task first")
	}
	return nil
}

// ReReviewInput is what the rules for asking for another review need to know.
type ReReviewInput struct {
	State            string
	HasRepo          bool
	HasCurrentPR     bool
	ReviewCoversHead bool // a review already exists for the pull request's current commit
}

// CheckRequestReReview: only the assignee, only while the task is In Review, and only when the
// current commit has no review yet (each review uses model quota).
func CheckRequestReReview(in ReReviewInput, a Actor) error {
	switch {
	case !a.IsAssignee:
		return denied("only the assignee can request a re-review")
	case in.State != "in_review":
		return blocked("a re-review can only be requested while the task is in review")
	case !in.HasRepo:
		return blocked("the project has no GitHub repository set")
	case !in.HasCurrentPR:
		return blocked("the task has no open pull request")
	case in.ReviewCoversHead:
		return blocked("the latest review already covers the pull request's current commit")
	}
	return nil
}

// ApproveInput is what the rules for approving a task need to know.
type ApproveInput struct {
	State              string
	AcceptanceCriteria string
	AssigneeID         string // "" when nobody
	ApproverID         string
	CallerIsBot        bool
}

// CheckApprove: approval is always a person, a Mentor on the project or an Admin, and the task
// must be In Review with acceptance criteria. It reports whether the approver is also the
// assignee. That is allowed, and the timeline marks it.
func CheckApprove(in ApproveInput, a Actor) (selfApproved bool, err error) {
	switch {
	case in.CallerIsBot:
		return false, denied("approval is always made by a person")
	case !a.manages():
		return false, denied("only mentors and admins can approve a task")
	case in.State != "in_review":
		return false, blocked("only a task in review can be approved")
	case strings.TrimSpace(in.AcceptanceCriteria) == "":
		return false, blocked("the task has no acceptance criteria")
	}
	return in.AssigneeID != "" && in.AssigneeID == in.ApproverID, nil
}
