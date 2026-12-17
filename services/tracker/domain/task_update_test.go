package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func outcome(err error) string {
	var perm *PermissionError
	var rule *RuleError
	var val *ValidationError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &perm):
		return "denied"
	case errors.As(err, &rule):
		return "rule"
	case errors.As(err, &val):
		return "invalid"
	}
	return "other: " + err.Error()
}

var (
	mentor   = Actor{IsMentor: true}
	admin    = Actor{IsAdmin: true}
	assignee = Actor{IsAssignee: true}
	stranger = Actor{}
)

func TestStateMoves(t *testing.T) {
	cases := []struct {
		from, previous, to string
		who                Actor
		want               string
	}{
		{"backlog", "", "todo", mentor, "ok"},
		{"todo", "", "in_progress", mentor, "ok"},
		{"in_review", "", "in_progress", mentor, "ok"},
		{"backlog", "", "blocked", mentor, "ok"},
		{"in_review", "", "blocked", mentor, "ok"},
		{"blocked", "in_progress", "in_progress", mentor, "ok"},
		{"blocked", "in_review", "in_review", mentor, "ok"},
		{"blocked", "", "todo", mentor, "ok"}, // nothing remembered: back to Todo
		{"blocked", "todo", "in_progress", mentor, "rule"},
		{"blocked", "todo", "cancelled", mentor, "ok"},
		{"done", "", "cancelled", mentor, "ok"},
		{"todo", "", "cancelled", mentor, "ok"},
		{"backlog", "", "in_progress", mentor, "rule"},
		{"todo", "", "backlog", mentor, "rule"},
		{"in_progress", "", "todo", mentor, "rule"},
		{"done", "", "todo", mentor, "rule"},
		{"done", "", "blocked", mentor, "rule"},
		{"cancelled", "", "todo", mentor, "rule"},
		{"in_progress", "", "in_review", mentor, "invalid"},
		{"in_progress", "", "done", mentor, "invalid"},
		{"in_review", "", "done", mentor, "invalid"},
		{"backlog", "", "todo", admin, "ok"},
		{"in_progress", "", "blocked", admin, "ok"},
		{"todo", "", "in_progress", assignee, "ok"},
		{"backlog", "", "todo", assignee, "denied"},
		{"in_progress", "", "blocked", assignee, "denied"},
		{"in_review", "", "in_progress", assignee, "denied"},
		{"in_progress", "", "cancelled", assignee, "denied"},
		{"blocked", "todo", "todo", assignee, "denied"},
		{"backlog", "", "in_progress", assignee, "rule"},
		{"in_progress", "", "in_review", assignee, "invalid"},
		{"todo", "", "in_progress", stranger, "denied"},
		{"backlog", "", "todo", stranger, "denied"},
	}
	for _, c := range cases {
		if got := outcome(CheckStateChange(c.from, c.to, c.previous, c.who)); got != c.want {
			t.Errorf("%s -> %s (previous %q) by %+v: expected %s, got %s", c.from, c.to, c.previous, c.who, c.want, got)
		}
	}
}

func taskNow() TaskState {
	return TaskState{
		Title: "Draw the map", Description: "Why", AcceptanceCriteria: "1. Works", State: "todo",
		Priority: "medium", Type: "feature", Estimate: 3, DueDate: "2027-03-14",
		ReviewerID:  "11111111-1111-4111-8111-111111111111",
		MilestoneID: "22222222-2222-4222-8222-222222222222",
		LabelIDs:    []string{"33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"},
	}
}

func i32p(n int32) *int32 { return &n }

func TestPlanningNothingOrTheSameValuesChangesNothing(t *testing.T) {
	if u, err := PlanTaskUpdate(taskNow(), TaskChanges{}, mentor); err != nil || !u.IsEmpty() {
		t.Fatalf("expected an empty plan, got %+v, %v", u, err)
	}
	labels := []string{"44444444-4444-4444-8444-444444444444", "33333333-3333-4333-8333-333333333333"} // other order
	u, err := PlanTaskUpdate(taskNow(), TaskChanges{
		Title: strp("  Draw the map "), Description: strp("Why"), AcceptanceCriteria: strp("1. Works"),
		State: strp("todo"), Priority: strp("medium"), Type: strp("feature"), Estimate: i32p(3),
		DueDate: strp("2027-03-14"), LabelIDs: &labels,
		ReviewerID:  strp(strings.ToUpper("11111111-1111-4111-8111-111111111111")),
		MilestoneID: strp("22222222-2222-4222-8222-222222222222"),
	}, mentor)
	if err != nil || !u.IsEmpty() {
		t.Fatalf("sending the current values should plan nothing, got %+v, %v", u, err)
	}
}

func TestOnlyDifferingFieldsArePlannedAndNamed(t *testing.T) {
	u, err := PlanTaskUpdate(taskNow(), TaskChanges{
		Title: strp("New title"), Description: strp("Why"), Priority: strp("urgent"), Estimate: i32p(8),
	}, mentor)

	if err != nil {
		t.Fatal(err)
	}
	if u.Title == nil || *u.Title != "New title" || u.Priority == nil || *u.Priority != "urgent" ||
		u.Estimate == nil || *u.Estimate != 8 || u.Description != nil || u.State != nil {
		t.Fatalf("unexpected plan %+v", u)
	}
	if !slices.Equal(u.Fields, []string{"title", "priority", "estimate"}) {
		t.Fatalf("expected the changed fields in order, got %v", u.Fields)
	}
}

func TestClearingFields(t *testing.T) {
	none := []string{}
	u, err := PlanTaskUpdate(taskNow(), TaskChanges{
		Description: strp(""), AcceptanceCriteria: strp(" "), ReviewerID: strp(""), MilestoneID: strp(""),
		DueDate: strp(""), Estimate: i32p(0), LabelIDs: &none,
	}, mentor)

	if err != nil {
		t.Fatal(err)
	}
	if u.Description == nil || *u.Description != "" || u.ReviewerID == nil || *u.ReviewerID != "" ||
		u.MilestoneID == nil || *u.MilestoneID != "" || u.DueDate == nil || *u.DueDate != "" ||
		u.Estimate == nil || *u.Estimate != 0 || u.LabelIDs == nil || len(*u.LabelIDs) != 0 {
		t.Fatalf("expected everything to be cleared, got %+v", u)
	}
}

func TestDevelopersMayOnlyMoveTheirOwnTask(t *testing.T) {
	_, err := PlanTaskUpdate(taskNow(), TaskChanges{Title: strp("Mine now")}, assignee)
	if outcome(err) != "denied" {
		t.Fatalf("editing a field should be denied, got %v", err)
	}
	u, err := PlanTaskUpdate(taskNow(), TaskChanges{Title: strp("Draw the map"), State: strp("in_progress")}, assignee)
	if err != nil || u.State == nil || *u.State != "in_progress" || len(u.Fields) != 0 {
		t.Fatalf("an unchanged field plus a legal move should pass, got %+v, %v", u, err)
	}
}

func TestBlockingRemembersTheStateAndUnblockingForgetsIt(t *testing.T) {
	blockedPlan, err := PlanTaskUpdate(taskNow(), TaskChanges{State: strp("blocked")}, mentor)
	if err != nil || blockedPlan.PreviousState == nil || *blockedPlan.PreviousState != "todo" {
		t.Fatalf("expected the old state to be remembered, got %+v, %v", blockedPlan, err)
	}
	cur := taskNow()
	cur.State, cur.PreviousState = "blocked", "todo"
	back, err := PlanTaskUpdate(cur, TaskChanges{State: strp("todo")}, mentor)
	if err != nil || back.PreviousState == nil || *back.PreviousState != "" {
		t.Fatalf("expected the remembered state to be cleared, got %+v, %v", back, err)
	}
}

func TestInvalidTaskChangesAreRejected(t *testing.T) {
	many := make([]string, 21)
	for i := range many {
		many[i] = strings.Repeat("a", 8) + "-1111-4111-8111-" + strings.Repeat("0", 11) + string(rune('a'+i%26))
	}
	bad := []string{"bug"}
	cases := map[string]TaskChanges{
		"an empty title":            {Title: strp("  ")},
		"a title too long":          {Title: strp(strings.Repeat("x", 201))},
		"a multi-line title":        {Title: strp("a\nb")},
		"a description too long":    {Description: strp(strings.Repeat("x", 20001))},
		"an unknown priority":       {Priority: strp("whenever")},
		"an unknown type":           {Type: strp("epic")},
		"a reviewer that is no id":  {ReviewerID: strp("riya")},
		"a milestone that is no id": {MilestoneID: strp("beta")},
		"a negative estimate":       {Estimate: i32p(-1)},
		"an estimate over 1000":     {Estimate: i32p(1001)},
		"a label that is no id":     {LabelIDs: &bad},
		"more than 20 labels":       {LabelIDs: &many},
	}
	for name, in := range cases {
		if _, err := PlanTaskUpdate(taskNow(), in, mentor); outcome(err) != "invalid" {
			t.Errorf("%s: expected a validation error, got %v", name, err)
		}
	}
}
