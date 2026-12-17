package domain

import (
	"errors"
	"strings"
	"testing"
)

func handoffOutcome(err error) string {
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
	return "other"
}

func TestHandoffNotesAreTrimmedAndLimited(t *testing.T) {
	got, err := CleanHandoffNote("  Start with the tiles\nthen the legend \n")
	if err != nil || got != "Start with the tiles\nthen the legend" {
		t.Fatalf("unexpected note %q, %v", got, err)
	}
	if got, err := CleanHandoffNote("   "); err != nil || got != "" {
		t.Fatalf("an empty note is allowed, got %q, %v", got, err)
	}
	if _, err := CleanHandoffNote(strings.Repeat("é", 2000)); err != nil {
		t.Fatalf("2000 characters should fit: %v", err)
	}
	bad := map[string]string{"too long": strings.Repeat("a", 2001), "control character": "bad\x00note"}
	for name, raw := range bad {
		if _, err := CleanHandoffNote(raw); handoffOutcome(err) != "invalid" {
			t.Errorf("%s: expected a validation error, got %v", name, err)
		}
	}
}

func TestHandoffRules(t *testing.T) {
	manager := Actor{IsMentor: true}
	good := HandoffInput{State: "backlog", ToID: "aman", ToDeveloper: true, ToUsable: true}
	with := func(change func(*HandoffInput)) HandoffInput {
		in := good
		change(&in)
		return in
	}
	cases := []struct {
		name  string
		in    HandoffInput
		actor Actor
		want  string
		todo  bool
	}{
		{"a mentor hands a backlog task over", good, manager, "ok", true},
		{"an admin hands a todo task over", with(func(i *HandoffInput) { i.State = "todo" }), Actor{IsAdmin: true}, "ok", false},
		{"a started task keeps its state", with(func(i *HandoffInput) { i.State = "in_progress"; i.AssigneeID = "kiran" }), manager, "ok", false},
		{"a blocked task can change hands", with(func(i *HandoffInput) { i.State = "blocked" }), manager, "ok", false},
		{"the assignee cannot hand off", good, Actor{IsAssignee: true}, "denied", false},
		{"a plain member cannot hand off", good, Actor{}, "denied", false},
		{"an agent cannot hand off", with(func(i *HandoffInput) { i.CallerIsBot = true }), manager, "denied", false},
		{"a done task is closed", with(func(i *HandoffInput) { i.State = "done" }), manager, "rule", false},
		{"a cancelled task is closed", with(func(i *HandoffInput) { i.State = "cancelled" }), manager, "rule", false},
		{"the target must be a developer here", with(func(i *HandoffInput) { i.ToDeveloper = false }), manager, "invalid", false},
		{"the target must be active and human", with(func(i *HandoffInput) { i.ToUsable = false }), manager, "invalid", false},
		{"the same assignee is refused", with(func(i *HandoffInput) { i.AssigneeID = "aman" }), manager, "rule", false},
	}
	for _, c := range cases {
		plan, err := PlanHandoff(c.in, c.actor)
		if got := handoffOutcome(err); got != c.want {
			t.Errorf("%s: expected %s, got %s (%v)", c.name, c.want, got, err)
			continue
		}
		if err == nil && plan.MoveToTodo != c.todo {
			t.Errorf("%s: expected MoveToTodo %v, got %v", c.name, c.todo, plan.MoveToTodo)
		}
	}
}
