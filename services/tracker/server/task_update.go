package server

import (
	"context"
	"errors"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	"tracker/domain"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// UpdateTask changes a task's fields and/or state. Mentors on the project and admins may change
// anything; a developer may only move the state of their own task, following the transition table.
// The change, its timeline entries and its events are saved in one transaction.
func (s *Server) UpdateTask(ctx context.Context, req *trackerpb.UpdateTaskRequest) (*trackerpb.Task, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	ref, err := domain.ParseTaskRef(req.GetTask())
	if err != nil {
		return nil, invalidArgument(err)
	}
	changes, err := taskChanges(req)
	if err != nil {
		return nil, err
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	updated := task
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		// Work from the task as it is now: someone may have changed it since it was read.
		current, err := tx.FindTaskByID(ctx, task.ID)
		if err != nil {
			return err
		}
		previous, err := tx.TaskPreviousState(ctx, current.ID)
		if err != nil {
			return err
		}
		roles, err := tx.ProjectRoles(ctx, current.ProjectID, caller.MemberID)
		if err != nil {
			return err
		}
		labels, err := tx.TaskLabels(ctx, []string{current.ID})
		if err != nil {
			return err
		}
		actor := domain.Actor{
			IsAdmin:    caller.IsAdmin(),
			IsMentor:   slices.Contains(roles, "mentor"),
			IsAssignee: current.AssigneeID != "" && current.AssigneeID == caller.MemberID,
		}
		plan, err := domain.PlanTaskUpdate(taskStateOf(current, previous, labels[current.ID]), changes, actor)
		if err != nil {
			return taskRuleError(err)
		}
		updated = current
		if plan.IsEmpty() {
			return nil
		}
		if err := checkUpdateReferences(ctx, tx, current.ProjectID, plan); err != nil {
			return err
		}
		saved, err := tx.UpdateTask(ctx, current.ID, store.TaskUpdate{
			Title: plan.Title, Description: plan.Description, AcceptanceCriteria: plan.AcceptanceCriteria,
			State: plan.State, PreviousState: plan.PreviousState, Priority: plan.Priority, Type: plan.Type,
			ReviewerID: plan.ReviewerID, MilestoneID: plan.MilestoneID, DueDate: plan.DueDate, Estimate: plan.Estimate,
		})
		if err != nil {
			return err
		}
		if plan.LabelIDs != nil {
			if err := tx.ReplaceTaskLabels(ctx, current.ID, *plan.LabelIDs); err != nil {
				return err
			}
		}
		if err := recordTaskChanges(ctx, tx, caller.MemberID, corrID, current, saved, plan); err != nil {
			return err
		}
		updated = saved
		return nil
	})
	if err != nil {
		return nil, failed(ctx, "update task", err)
	}
	return s.taskReply(ctx, updated)
}

// taskChanges turns the request into what the rules work with. Unknown enum values are refused here.
func taskChanges(req *trackerpb.UpdateTaskRequest) (domain.TaskChanges, error) {
	c := domain.TaskChanges{
		Title: req.Title, Description: req.Description, AcceptanceCriteria: req.AcceptanceCriteria,
		ReviewerID: req.ReviewerId, MilestoneID: req.MilestoneId, Estimate: req.Estimate,
	}
	if req.State != nil {
		text := taskStateText(*req.State)
		if text == "" {
			return c, status.Error(codes.InvalidArgument, "state must be a known state")
		}
		c.State = &text
	}
	if req.Priority != nil {
		text := priorityText(*req.Priority)
		if text == "" {
			return c, status.Error(codes.InvalidArgument, "priority must be a known priority")
		}
		c.Priority = &text
	}
	if req.Type != nil {
		text := taskTypeText(*req.Type)
		if text == "" {
			return c, status.Error(codes.InvalidArgument, "type must be a known type")
		}
		c.Type = &text
	}
	if req.LabelIds != nil {
		ids := slices.Clone(req.LabelIds.GetIds())
		if ids == nil {
			ids = []string{}
		}
		c.LabelIDs = &ids
	}
	due, present, err := dateFromProto(req.GetDueDate())
	if err != nil {
		return c, err
	}
	if present {
		c.DueDate = &due
	}
	return c, nil
}

func taskStateOf(t store.Task, previous string, labels []store.Label) domain.TaskState {
	ids := make([]string, 0, len(labels))
	for _, l := range labels {
		ids = append(ids, l.ID)
	}
	return domain.TaskState{
		Title: t.Title, Description: t.Description, AcceptanceCriteria: t.AcceptanceCriteria,
		State: t.State, PreviousState: previous, Priority: t.Priority, Type: t.Type,
		ReviewerID: t.ReviewerID, MilestoneID: t.MilestoneID, DueDate: t.DueDate, Estimate: t.Estimate,
		LabelIDs: ids,
	}
}

// taskRuleError turns a failed rule into the matching gRPC status.
func taskRuleError(err error) error {
	var perm *domain.PermissionError
	if errors.As(err, &perm) {
		return status.Error(codes.PermissionDenied, perm.Message)
	}
	return planError(err)
}

// checkUpdateReferences makes sure a new reviewer, milestone and labels fit the project. Clearing needs no check.
func checkUpdateReferences(ctx context.Context, tx *store.Store, projectID string, plan domain.TaskUpdate) error {
	refs := domain.NewTask{}
	if plan.ReviewerID != nil {
		refs.ReviewerID = *plan.ReviewerID
	}
	if plan.MilestoneID != nil {
		refs.MilestoneID = *plan.MilestoneID
	}
	if plan.LabelIDs != nil {
		refs.LabelIDs = *plan.LabelIDs
	}
	return checkTaskReferences(ctx, tx, projectID, refs)
}

// recordTaskChanges writes the timeline entries and events a change calls for.
func recordTaskChanges(ctx context.Context, tx *store.Store, actorID, corrID string, before, after store.Task, plan domain.TaskUpdate) error {
	if plan.State != nil {
		entry := store.TimelineEntry{
			TaskID: after.ID, ActorID: actorID, Type: "state_changed",
			Data: map[string]any{"from": before.State, "to": after.State},
		}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		ev := events.NewEnvelope("task.state_changed", corrID)
		ev.Payload = &eventspb.EventEnvelope_TaskStateChanged{TaskStateChanged: &eventspb.TaskStateChanged{
			TaskId: after.ID, ProjectId: after.ProjectID, Key: after.Key(),
			FromState: before.State, ToState: after.State, ActorId: actorID,
		}}
		if err := tx.AddEvent(ctx, ev); err != nil {
			return err
		}
	}
	if len(plan.Fields) > 0 {
		entry := store.TimelineEntry{TaskID: after.ID, ActorID: actorID, Type: "edited", Data: map[string]any{"fields": plan.Fields}}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
	}
	if plan.Title != nil {
		ev := events.NewEnvelope("task.renamed", corrID)
		ev.Payload = &eventspb.EventEnvelope_TaskRenamed{TaskRenamed: &eventspb.TaskRenamed{
			TaskId: after.ID, Key: after.Key(), Title: after.Title,
		}}
		return tx.AddEvent(ctx, ev)
	}
	return nil
}
