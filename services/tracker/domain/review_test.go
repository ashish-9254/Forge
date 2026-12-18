package domain

import (
	"strings"
	"testing"
)

func TestApprovalNotesAreTrimmedAndLimited(t *testing.T) {
	got, err := CleanApprovalNote("  Looks right\n")
	if err != nil || got != "Looks right" {
		t.Fatalf("unexpected note %q, %v", got, err)
	}
	if got, err := CleanApprovalNote(" "); err != nil || got != "" {
		t.Fatalf("an empty note is allowed, got %q, %v", got, err)
	}
	if _, err := CleanApprovalNote(strings.Repeat("é", 2000)); err != nil {
		t.Fatalf("2000 characters should fit: %v", err)
	}
	for _, raw := range []string{strings.Repeat("a", 2001), "bad\x00note"} {
		if _, err := CleanApprovalNote(raw); handoffOutcome(err) != "invalid" {
			t.Errorf("%.12q: expected a validation error, got %v", raw, err)
		}
	}
}

func TestSubmitForReviewRules(t *testing.T) {
	assignee := Actor{IsAssignee: true}
	good := SubmitInput{State: "in_progress", AcceptanceCriteria: "1. The map shows every tile", HasRepo: true, HasCurrentPR: true}
	with := func(change func(*SubmitInput)) SubmitInput {
		in := good
		change(&in)
		return in
	}
	cases := []struct {
		name  string
		in    SubmitInput
		actor Actor
		want  string
	}{
		{"the assignee submits", good, assignee, "ok"},
		{"a mentor who is not the assignee", good, Actor{IsMentor: true}, "denied"},
		{"an admin who is not the assignee", good, Actor{IsAdmin: true}, "denied"},
		{"already in review", with(func(i *SubmitInput) { i.State = "in_review" }), assignee, "rule"},
		{"not started", with(func(i *SubmitInput) { i.State = "todo" }), assignee, "rule"},
		{"blank acceptance criteria", with(func(i *SubmitInput) { i.AcceptanceCriteria = " \n" }), assignee, "rule"},
		{"no repository", with(func(i *SubmitInput) { i.HasRepo = false }), assignee, "rule"},
		{"no pull request", with(func(i *SubmitInput) { i.HasCurrentPR = false }), assignee, "rule"},
	}
	for _, c := range cases {
		if got := handoffOutcome(CheckSubmitForReview(c.in, c.actor)); got != c.want {
			t.Errorf("%s: expected %s, got %s", c.name, c.want, got)
		}
	}
}

func TestReReviewRules(t *testing.T) {
	assignee := Actor{IsAssignee: true}
	good := ReReviewInput{State: "in_review", HasRepo: true, HasCurrentPR: true}
	with := func(change func(*ReReviewInput)) ReReviewInput {
		in := good
		change(&in)
		return in
	}
	cases := []struct {
		name  string
		in    ReReviewInput
		actor Actor
		want  string
	}{
		{"the assignee asks again", good, assignee, "ok"},
		{"a mentor cannot ask", good, Actor{IsMentor: true}, "denied"},
		{"not in review", with(func(i *ReReviewInput) { i.State = "in_progress" }), assignee, "rule"},
		{"no repository", with(func(i *ReReviewInput) { i.HasRepo = false }), assignee, "rule"},
		{"no pull request", with(func(i *ReReviewInput) { i.HasCurrentPR = false }), assignee, "rule"},
		{"the commit is already reviewed", with(func(i *ReReviewInput) { i.ReviewCoversHead = true }), assignee, "rule"},
	}
	for _, c := range cases {
		if got := handoffOutcome(CheckRequestReReview(c.in, c.actor)); got != c.want {
			t.Errorf("%s: expected %s, got %s", c.name, c.want, got)
		}
	}
}

func TestApprovalRules(t *testing.T) {
	good := ApproveInput{State: "in_review", AcceptanceCriteria: "1. The map shows every tile", AssigneeID: "aman", ApproverID: "riya"}
	with := func(change func(*ApproveInput)) ApproveInput {
		in := good
		change(&in)
		return in
	}
	cases := []struct {
		name  string
		in    ApproveInput
		actor Actor
		want  string
		self  bool
	}{
		{"a mentor approves", good, Actor{IsMentor: true}, "ok", false},
		{"an admin approves", good, Actor{IsAdmin: true}, "ok", false},
		{"a mentor approves their own task", with(func(i *ApproveInput) { i.ApproverID = "aman" }), Actor{IsMentor: true, IsAssignee: true}, "ok", true},
		{"an unassigned task is nobody's own", with(func(i *ApproveInput) { i.AssigneeID = "" }), Actor{IsMentor: true}, "ok", false},
		{"a developer cannot approve", good, Actor{IsAssignee: true}, "denied", false},
		{"an agent cannot approve", with(func(i *ApproveInput) { i.CallerIsBot = true }), Actor{IsAdmin: true}, "denied", false},
		{"only a task in review", with(func(i *ApproveInput) { i.State = "in_progress" }), Actor{IsMentor: true}, "rule", false},
		{"a done task stays done", with(func(i *ApproveInput) { i.State = "done" }), Actor{IsMentor: true}, "rule", false},
		{"no acceptance criteria", with(func(i *ApproveInput) { i.AcceptanceCriteria = "  " }), Actor{IsMentor: true}, "rule", false},
	}
	for _, c := range cases {
		self, err := CheckApprove(c.in, c.actor)
		if got := handoffOutcome(err); got != c.want {
			t.Errorf("%s: expected %s, got %s (%v)", c.name, c.want, got, err)
			continue
		}
		if self != c.self {
			t.Errorf("%s: expected self-approved %v, got %v", c.name, c.self, self)
		}
	}
}
