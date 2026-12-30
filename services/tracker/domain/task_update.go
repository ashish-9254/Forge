package domain

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Actor says who is trying to change a task, as far as the rules care.
type Actor struct {
	IsAdmin    bool
	IsMentor   bool // a Mentor on the task's project (Mentor and Developer counts as Mentor)
	IsAssignee bool
	IsTriage   bool // the Triage agent
}

func (a Actor) manages() bool { return a.IsAdmin || a.IsMentor }

// PermissionError means this person may not do this. It is safe to show to them.
type PermissionError struct{ Message string }

func (e *PermissionError) Error() string { return e.Message }

func denied(format string, args ...any) error {
	return &PermissionError{Message: fmt.Sprintf(format, args...)}
}

var stateNames = map[string]string{
	"backlog": "Backlog", "todo": "Todo", "in_progress": "In Progress", "in_review": "In Review",
	"blocked": "Blocked", "done": "Done", "cancelled": "Cancelled",
}

type move struct{ from, to string }

const (
	byManager  = iota // a Mentor on the project, or an Admin
	byAssignee        // the task's assignee, or a manager
)

// moves are the ordinary state changes made through UpdateTask. Moves to Blocked and Cancelled and
// the return from Blocked are handled in CheckStateChange. In Review and Done have their own calls.
var moves = map[move]int{
	{"backlog", "todo"}:          byManager,
	{"todo", "in_progress"}:      byAssignee,
	{"in_review", "in_progress"}: byManager,
}

// CheckStateChange applies the transition table to a move from one state to another (from != to).
// previous is the state a Blocked task will go back to. It returns a *ValidationError for a target
// that has its own call, a *RuleError for a move the table does not have, and a *PermissionError
// when the move exists but this person may not make it.
func CheckStateChange(from, to, previous string, a Actor) error {
	switch {
	case from == "cancelled":
		return blocked("a cancelled task cannot be moved")
	case from == "blocked":
		if !a.manages() {
			return denied("only mentors and admins can unblock a task")
		}
		back := previous
		if back == "" {
			back = "todo"
		}
		if to != back && to != "cancelled" {
			return blocked("a blocked task goes back to its previous state, %s", stateNames[back])
		}
		return nil
	case to == "in_review":
		return invalid("a task moves to In Review by being submitted for review")
	case to == "done":
		return invalid("a task moves to Done by being approved")
	case to == "blocked" || to == "cancelled":
		if from == "done" && to == "blocked" {
			return blocked("a done task cannot be blocked")
		}
		if !a.manages() {
			return denied("only mentors and admins can move a task to %s", stateNames[to])
		}
		return nil
	case from == "done":
		return blocked("a done task can only be cancelled")
	}
	need, ok := moves[move{from, to}]
	if !ok {
		return blocked("a task cannot move from %s to %s", stateNames[from], stateNames[to])
	}
	if need == byManager && !a.manages() {
		return denied("only mentors and admins can move a task from %s to %s", stateNames[from], stateNames[to])
	}
	if need == byAssignee && !a.manages() && !a.IsAssignee {
		return denied("only the task's assignee, mentors and admins can move a task from %s to %s", stateNames[from], stateNames[to])
	}
	return nil
}

// TaskState is a task as it is now, as far as the update rules care.
type TaskState struct {
	Title, Description, AcceptanceCriteria string
	State, PreviousState, Priority, Type   string
	ReviewerID, MilestoneID, DueDate       string // DueDate is YYYY-MM-DD
	Estimate                               int
	LabelIDs                               []string
}

// TaskChanges is what a caller asked for. A nil field means "leave it alone". An empty
// description, criteria, reviewer, milestone or date, an estimate of 0 and an empty label set mean "clear it".
type TaskChanges struct {
	Title, Description, AcceptanceCriteria, State, Priority, Type *string
	ReviewerID, MilestoneID, DueDate                              *string
	Estimate                                                      *int32
	LabelIDs                                                      *[]string // the whole new set
}

// TaskUpdate is what actually has to be written: only the fields whose value differs.
type TaskUpdate struct {
	Title, Description, AcceptanceCriteria, Priority, Type *string
	ReviewerID, MilestoneID, DueDate                       *string
	Estimate                                               *int32
	LabelIDs                                               *[]string
	State                                                  *string
	PreviousState                                          *string  // a pointer to "" clears it
	Fields                                                 []string // changed fields other than the state, for the timeline
}

func (u TaskUpdate) IsEmpty() bool {
	return u.Title == nil && u.Description == nil && u.AcceptanceCriteria == nil && u.Priority == nil &&
		u.Type == nil && u.ReviewerID == nil && u.MilestoneID == nil && u.DueDate == nil &&
		u.Estimate == nil && u.LabelIDs == nil && u.State == nil
}

// PlanTaskUpdate checks a requested change against the task's current state and returns only
// what really changes. Errors are a *ValidationError, a *RuleError or a *PermissionError.
func PlanTaskUpdate(cur TaskState, in TaskChanges, a Actor) (TaskUpdate, error) {
	var u TaskUpdate
	changed := func(name string) { u.Fields = append(u.Fields, name) }

	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if err := checkTitle(title); err != nil {
			return TaskUpdate{}, err
		}
		if title != cur.Title {
			u.Title = &title
			changed("title")
		}
	}
	if in.Description != nil {
		text := strings.TrimSpace(*in.Description)
		if err := checkLongText("description", text); err != nil {
			return TaskUpdate{}, err
		}
		if text != cur.Description {
			u.Description = &text
			changed("description")
		}
	}
	if in.AcceptanceCriteria != nil {
		text := strings.TrimSpace(*in.AcceptanceCriteria)
		if err := checkLongText("acceptance criteria", text); err != nil {
			return TaskUpdate{}, err
		}
		if text != cur.AcceptanceCriteria {
			u.AcceptanceCriteria = &text
			changed("acceptance_criteria")
		}
	}
	if in.Priority != nil {
		if !slices.Contains(taskPriorities, *in.Priority) {
			return TaskUpdate{}, invalid("the priority must be urgent, high, medium or low")
		}
		if *in.Priority != cur.Priority {
			p := *in.Priority
			u.Priority = &p
			changed("priority")
		}
	}
	if in.Type != nil {
		if !slices.Contains(taskTypes, *in.Type) {
			return TaskUpdate{}, invalid("the type must be feature, bug, chore or docs")
		}
		if *in.Type != cur.Type {
			ty := *in.Type
			u.Type = &ty
			changed("type")
		}
	}
	if in.ReviewerID != nil {
		id, err := CleanID("reviewer_id", *in.ReviewerID)
		if err != nil {
			return TaskUpdate{}, err
		}
		if id != cur.ReviewerID {
			u.ReviewerID = &id
			changed("reviewer")
		}
	}
	if in.MilestoneID != nil {
		id, err := CleanID("milestone_id", *in.MilestoneID)
		if err != nil {
			return TaskUpdate{}, err
		}
		if id != cur.MilestoneID {
			u.MilestoneID = &id
			changed("milestone")
		}
	}
	if in.DueDate != nil && *in.DueDate != cur.DueDate {
		date := *in.DueDate
		u.DueDate = &date
		changed("due_date")
	}
	if in.Estimate != nil {
		if *in.Estimate < 0 || *in.Estimate > maxEstimate {
			return TaskUpdate{}, invalid("the estimate must be between 0 and %d points", maxEstimate)
		}
		if int(*in.Estimate) != cur.Estimate {
			e := *in.Estimate
			u.Estimate = &e
			changed("estimate")
		}
	}
	if in.LabelIDs != nil {
		ids, err := cleanLabelSet(*in.LabelIDs)
		if err != nil {
			return TaskUpdate{}, err
		}
		if !sameSet(ids, cur.LabelIDs) {
			u.LabelIDs = &ids
			changed("labels")
		}
	}
	if len(u.Fields) > 0 && !a.manages() {
		return TaskUpdate{}, denied("only mentors and admins can edit a task's fields; you can move your own task between states")
	}

	if in.State != nil && *in.State != cur.State {
		if err := CheckStateChange(cur.State, *in.State, cur.PreviousState, a); err != nil {
			return TaskUpdate{}, err
		}
		to := *in.State
		u.State = &to
		switch {
		case to == "blocked": // remember where to go back to
			from := cur.State
			u.PreviousState = &from
		case cur.State == "blocked":
			none := ""
			u.PreviousState = &none
		}
	}
	return u, nil
}

func checkTitle(title string) error {
	if title == "" {
		return invalid("the title is required")
	}
	if utf8.RuneCountInString(title) > maxTitleLength {
		return invalid("the title can be at most %d characters", maxTitleLength)
	}
	if strings.ContainsFunc(title, unicode.IsControl) {
		return invalid("the title must be a single line")
	}
	return nil
}

func checkLongText(what, text string) error {
	if utf8.RuneCountInString(text) > maxTaskTextLength {
		return invalid("the %s can be at most %d characters", what, maxTaskTextLength)
	}
	return nil
}

// cleanLabelSet returns label ids in standard form without repeats. An empty set is valid (it clears the labels).
func cleanLabelSet(raw []string) ([]string, error) {
	seen := map[string]bool{}
	ids := []string{}
	for _, r := range raw {
		id, err := CleanID("label_ids", r)
		if err != nil {
			return nil, err
		}
		if id == "" {
			return nil, invalid("label_ids must not contain an empty id")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > maxLabelsPerTask {
		return nil, invalid("a task can have at most %d labels", maxLabelsPerTask)
	}
	return ids, nil
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
