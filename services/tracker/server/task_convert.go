package server

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

func toTaskSummary(t store.Task, labels []store.Label, people map[string]*identitypb.MemberSummary) *trackerpb.TaskSummary {
	out := &trackerpb.TaskSummary{
		Id: t.ID, Key: t.Key(), Title: t.Title,
		State:    taskStateProto(t.State),
		Priority: priorityProto(t.Priority),
		Type:     taskTypeProto(t.Type),
		Assignee: memberOrID(people, t.AssigneeID),
		DueDate:  dateToProto(t.DueDate), MilestoneId: t.MilestoneID,
		HasOpenBlockers: t.HasOpenBlockers,
		UpdatedAt:       timestamppb.New(t.UpdatedAt),
	}
	for _, l := range labels {
		out.Labels = append(out.Labels, toLabel(l))
	}
	return out
}

func toTask(t store.Task, labels []store.Label, subtasks []store.Subtask, blocking, blockedBy []store.TaskLink,
	people map[string]*identitypb.MemberSummary) *trackerpb.Task {
	out := &trackerpb.Task{
		Summary:   toTaskSummary(t, labels, people),
		ProjectId: t.ProjectID, Description: t.Description, AcceptanceCriteria: t.AcceptanceCriteria,
		Reviewer:  memberOrID(people, t.ReviewerID),
		Creator:   memberOrID(people, t.CreatorID),
		Estimate:  int32(t.Estimate),
		CreatedAt: timestamppb.New(t.CreatedAt),
	}
	for _, st := range subtasks {
		out.Subtasks = append(out.Subtasks, &trackerpb.Subtask{Id: st.ID, Text: st.Text, Done: st.Done, Position: int32(st.Position)})
	}
	for _, l := range blocking {
		out.Blocks = append(out.Blocks, toTaskRef(l))
	}
	for _, l := range blockedBy {
		out.BlockedBy = append(out.BlockedBy, toTaskRef(l))
	}
	return out
}

func toTaskRef(l store.TaskLink) *trackerpb.TaskRef {
	return &trackerpb.TaskRef{Id: l.ID, Key: l.Key, Title: l.Title, State: taskStateProto(l.State)}
}

// memberOrID returns the member for an id, or only the id when the name cannot be found right
// now (not cached and Identity unreachable). An empty id gives nil.
func memberOrID(people map[string]*identitypb.MemberSummary, id string) *identitypb.MemberSummary {
	if id == "" {
		return nil
	}
	if m := people[id]; m != nil {
		return m
	}
	return &identitypb.MemberSummary{Id: id}
}

// ---- page tokens ----

func encodeCursor(t store.Task) string {
	raw := t.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + t.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(token string) (store.TaskCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return store.TaskCursor{}, err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return store.TaskCursor{}, errors.New("malformed token")
	}
	when, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return store.TaskCursor{}, err
	}
	if _, err := uuid.Parse(id); err != nil {
		return store.TaskCursor{}, err
	}
	return store.TaskCursor{UpdatedAt: when, ID: id}, nil
}

// ---- enums ----

func taskStateProto(s string) trackerpb.TaskState {
	switch s {
	case "backlog":
		return trackerpb.TaskState_TASK_STATE_BACKLOG
	case "todo":
		return trackerpb.TaskState_TASK_STATE_TODO
	case "in_progress":
		return trackerpb.TaskState_TASK_STATE_IN_PROGRESS
	case "in_review":
		return trackerpb.TaskState_TASK_STATE_IN_REVIEW
	case "blocked":
		return trackerpb.TaskState_TASK_STATE_BLOCKED
	case "done":
		return trackerpb.TaskState_TASK_STATE_DONE
	case "cancelled":
		return trackerpb.TaskState_TASK_STATE_CANCELLED
	}
	return trackerpb.TaskState_TASK_STATE_UNSPECIFIED
}

// taskStateText returns "" for an unspecified or unknown state.
func taskStateText(s trackerpb.TaskState) string {
	switch s {
	case trackerpb.TaskState_TASK_STATE_BACKLOG:
		return "backlog"
	case trackerpb.TaskState_TASK_STATE_TODO:
		return "todo"
	case trackerpb.TaskState_TASK_STATE_IN_PROGRESS:
		return "in_progress"
	case trackerpb.TaskState_TASK_STATE_IN_REVIEW:
		return "in_review"
	case trackerpb.TaskState_TASK_STATE_BLOCKED:
		return "blocked"
	case trackerpb.TaskState_TASK_STATE_DONE:
		return "done"
	case trackerpb.TaskState_TASK_STATE_CANCELLED:
		return "cancelled"
	}
	return ""
}

func priorityProto(s string) trackerpb.Priority {
	switch s {
	case "urgent":
		return trackerpb.Priority_PRIORITY_URGENT
	case "high":
		return trackerpb.Priority_PRIORITY_HIGH
	case "medium":
		return trackerpb.Priority_PRIORITY_MEDIUM
	case "low":
		return trackerpb.Priority_PRIORITY_LOW
	}
	return trackerpb.Priority_PRIORITY_UNSPECIFIED
}

// priorityText returns "" for an unspecified or unknown priority.
func priorityText(p trackerpb.Priority) string {
	switch p {
	case trackerpb.Priority_PRIORITY_URGENT:
		return "urgent"
	case trackerpb.Priority_PRIORITY_HIGH:
		return "high"
	case trackerpb.Priority_PRIORITY_MEDIUM:
		return "medium"
	case trackerpb.Priority_PRIORITY_LOW:
		return "low"
	}
	return ""
}

func taskTypeProto(s string) trackerpb.TaskType {
	switch s {
	case "feature":
		return trackerpb.TaskType_TASK_TYPE_FEATURE
	case "bug":
		return trackerpb.TaskType_TASK_TYPE_BUG
	case "chore":
		return trackerpb.TaskType_TASK_TYPE_CHORE
	case "docs":
		return trackerpb.TaskType_TASK_TYPE_DOCS
	}
	return trackerpb.TaskType_TASK_TYPE_UNSPECIFIED
}

// taskTypeText returns "" for an unspecified or unknown type.
func taskTypeText(t trackerpb.TaskType) string {
	switch t {
	case trackerpb.TaskType_TASK_TYPE_FEATURE:
		return "feature"
	case trackerpb.TaskType_TASK_TYPE_BUG:
		return "bug"
	case trackerpb.TaskType_TASK_TYPE_CHORE:
		return "chore"
	case trackerpb.TaskType_TASK_TYPE_DOCS:
		return "docs"
	}
	return ""
}
