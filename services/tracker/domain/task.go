package domain

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxTitleLength    = 200
	maxTaskTextLength = 20000
	maxEstimate       = 1000
	maxLabelsPerTask  = 20
)

var (
	taskTypes      = []string{"feature", "bug", "chore", "docs"}
	taskPriorities = []string{"urgent", "high", "medium", "low"}
	taskKeyPattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{1,9})-([0-9]{1,9})$`)
)

// NewTask is what a caller supplies to create a task. There is no assignee: only a handoff assigns.
type NewTask struct {
	Title, Description, AcceptanceCriteria string
	Type, Priority                         string
	Estimate                               int32
	ReviewerID, MilestoneID                string
	LabelIDs                               []string
}

// ValidateNewTask checks the input and returns it cleaned up: text trimmed, the priority
// defaulted to medium, ids in their standard form and labels without repeats.
func ValidateNewTask(in NewTask) (NewTask, error) {
	out := NewTask{
		Title:              strings.TrimSpace(in.Title),
		Description:        strings.TrimSpace(in.Description),
		AcceptanceCriteria: strings.TrimSpace(in.AcceptanceCriteria),
		Type:               strings.TrimSpace(in.Type),
		Priority:           strings.TrimSpace(in.Priority),
		Estimate:           in.Estimate,
	}
	if out.Title == "" {
		return NewTask{}, invalid("the title is required")
	}
	if utf8.RuneCountInString(out.Title) > maxTitleLength {
		return NewTask{}, invalid("the title can be at most %d characters", maxTitleLength)
	}
	if strings.ContainsFunc(out.Title, unicode.IsControl) {
		return NewTask{}, invalid("the title must be a single line")
	}
	if utf8.RuneCountInString(out.Description) > maxTaskTextLength {
		return NewTask{}, invalid("the description can be at most %d characters", maxTaskTextLength)
	}
	if utf8.RuneCountInString(out.AcceptanceCriteria) > maxTaskTextLength {
		return NewTask{}, invalid("the acceptance criteria can be at most %d characters", maxTaskTextLength)
	}
	if !slices.Contains(taskTypes, out.Type) {
		return NewTask{}, invalid("the type is required: feature, bug, chore or docs")
	}
	if out.Priority == "" {
		out.Priority = "medium"
	} else if !slices.Contains(taskPriorities, out.Priority) {
		return NewTask{}, invalid("the priority must be urgent, high, medium or low")
	}
	if out.Estimate < 0 || out.Estimate > maxEstimate {
		return NewTask{}, invalid("the estimate must be between 0 and %d points", maxEstimate)
	}

	var err error
	if out.ReviewerID, err = CleanID("reviewer_id", in.ReviewerID); err != nil {
		return NewTask{}, err
	}
	if out.MilestoneID, err = CleanID("milestone_id", in.MilestoneID); err != nil {
		return NewTask{}, err
	}
	seen := map[string]bool{}
	for _, raw := range in.LabelIDs {
		id, err := CleanID("label_ids", raw)
		if err != nil {
			return NewTask{}, err
		}
		if id == "" {
			return NewTask{}, invalid("label_ids must not contain an empty id")
		}
		if !seen[id] {
			seen[id] = true
			out.LabelIDs = append(out.LabelIDs, id)
		}
	}
	if len(out.LabelIDs) > maxLabelsPerTask {
		return NewTask{}, invalid("a task can have at most %d labels", maxLabelsPerTask)
	}
	return out, nil
}

// TaskRef points at a task, either by its id or by its key (CHK-142).
type TaskRef struct {
	ID         string // set when the caller gave an id
	ProjectKey string // set when the caller gave a key
	Number     int
}

// ParseTaskRef reads a task id or a key like CHK-142 (any letter case).
func ParseTaskRef(raw string) (TaskRef, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TaskRef{}, invalid("task is required")
	}
	if id, err := uuid.Parse(raw); err == nil {
		return TaskRef{ID: id.String()}, nil
	}
	m := taskKeyPattern.FindStringSubmatch(raw)
	if m == nil {
		return TaskRef{}, invalid("a task is written as its id or as a key like CHK-142")
	}
	number, err := strconv.Atoi(m[2])
	if err != nil || number < 1 {
		return TaskRef{}, invalid("a task key like CHK-142 needs a number of 1 or more")
	}
	return TaskRef{ProjectKey: strings.ToUpper(m[1]), Number: number}, nil
}
