package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxHandoffNoteLength = 2000

// CleanHandoffNote trims the optional note and checks it. Line breaks are allowed.
func CleanHandoffNote(raw string) (string, error) {
	note := strings.TrimSpace(raw)
	if utf8.RuneCountInString(note) > maxHandoffNoteLength {
		return "", invalid("the handoff note can be at most %d characters", maxHandoffNoteLength)
	}
	control := func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }
	if strings.ContainsFunc(note, control) {
		return "", invalid("the handoff note cannot contain control characters")
	}
	return note, nil
}

// HandoffInput is what the handoff rules need to know.
type HandoffInput struct {
	State       string // the task's state now
	AssigneeID  string // who has the task now; "" when nobody
	ToID        string // who it is going to
	ToDeveloper bool   // that person holds the developer role on this project
	ToUsable    bool   // that person is active and is a human
	CallerIsBot bool   // an agent is calling
}

// HandoffPlan says what a handoff changes besides the assignee.
type HandoffPlan struct {
	MoveToTodo bool // a Backlog task starts moving, so it becomes Todo
}

// PlanHandoff applies the handoff rules. It returns a *PermissionError when this caller may not
// hand off tasks, a *RuleError when the task cannot be handed off right now, and a
// *ValidationError when the target cannot take it.
func PlanHandoff(in HandoffInput, a Actor) (HandoffPlan, error) {
	switch {
	case in.CallerIsBot:
		return HandoffPlan{}, denied("an agent cannot assign work")
	case !a.manages():
		return HandoffPlan{}, denied("only mentors and admins can hand off a task")
	case in.State == "done" || in.State == "cancelled":
		return HandoffPlan{}, blocked("a %s task cannot be handed off", in.State)
	case !in.ToDeveloper || !in.ToUsable:
		return HandoffPlan{}, invalid("a task can only be handed to an active developer of its project")
	case in.ToID == in.AssigneeID:
		return HandoffPlan{}, blocked("the task is already assigned to that person")
	}
	return HandoffPlan{MoveToTodo: in.State == "backlog"}, nil
}
