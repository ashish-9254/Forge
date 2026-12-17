package server

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"tracker/auth"
	"tracker/domain"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// Handoff assigns a task to a developer of its project. Only a human Mentor on the project or an
// Admin may. A Backlog task becomes Todo. The handoff row, the assignee, the timeline entries and
// the events are saved in one transaction. The note goes on the timeline and in no event.
func (s *Server) Handoff(ctx context.Context, req *trackerpb.HandoffRequest) (*trackerpb.HandoffResult, error) {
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
	toID, err := parseMemberID(req.GetToMemberId())
	if err != nil {
		return nil, err
	}
	note, err := domain.CleanHandoffNote(req.GetNote())
	if err != nil {
		return nil, invalidArgument(err)
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}

	// Kinds and active flags come from the cache (Identity only fills gaps), so this works with Identity stopped.
	people, err := s.members.Resolve(ctx, []string{caller.MemberID, toID})
	if err != nil {
		return nil, internal(ctx, "resolve handoff people", err)
	}
	target := people[toID]
	if target == nil {
		return nil, status.Error(codes.InvalidArgument, "cannot confirm that person is a member")
	}
	callerIsBot := people[caller.MemberID].GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT
	usable := target.GetActive() && target.GetKind() == identitypb.MemberKind_MEMBER_KIND_HUMAN

	corrID := auth.CorrelationID(ctx)
	var updated store.Task
	var handoff store.Handoff
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		// Work from the task as it is now: someone may have changed it since it was read.
		current, err := tx.FindTaskByID(ctx, task.ID)
		if err != nil {
			return err
		}
		callerRoles, err := tx.ProjectRoles(ctx, current.ProjectID, caller.MemberID)
		if err != nil {
			return err
		}
		targetRoles, err := tx.ProjectRoles(ctx, current.ProjectID, toID)
		if err != nil {
			return err
		}
		plan, err := domain.PlanHandoff(domain.HandoffInput{
			State: current.State, AssigneeID: current.AssigneeID, ToID: toID,
			ToDeveloper: slices.Contains(targetRoles, "developer"), ToUsable: usable, CallerIsBot: callerIsBot,
		}, domain.Actor{IsAdmin: caller.IsAdmin(), IsMentor: slices.Contains(callerRoles, "mentor")})
		if err != nil {
			return taskRuleError(err)
		}
		var newState *string
		if plan.MoveToTodo {
			todo := "todo"
			newState = &todo
		}
		handoff, err = tx.InsertHandoff(ctx, store.Handoff{
			ID: uuid.NewString(), TaskID: current.ID, FromID: caller.MemberID, ToID: toID, Note: note,
		})
		if err != nil {
			return err
		}
		updated, err = tx.SetTaskAssignee(ctx, current.ID, toID, newState)
		if err != nil {
			return err
		}

		data := map[string]any{"handoff_id": handoff.ID, "to_id": toID}
		if note != "" {
			data["note"] = note
		}
		entry := store.TimelineEntry{TaskID: current.ID, ActorID: caller.MemberID, Type: "handoff", Data: data}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		ev := events.NewEnvelope("task.handed_off", corrID)
		ev.Payload = &eventspb.EventEnvelope_TaskHandedOff{TaskHandedOff: &eventspb.TaskHandedOff{
			TaskId: current.ID, ProjectId: current.ProjectID, Key: current.Key(), HandoffId: handoff.ID,
			FromMemberId: caller.MemberID, ToMemberId: toID, // deliberately no note
		}}
		if err := tx.AddEvent(ctx, ev); err != nil {
			return err
		}
		if !plan.MoveToTodo {
			return nil
		}
		moved := store.TimelineEntry{
			TaskID: current.ID, ActorID: caller.MemberID, Type: "state_changed",
			Data: map[string]any{"from": current.State, "to": updated.State},
		}
		if err := tx.AddTimelineEntry(ctx, moved); err != nil {
			return err
		}
		change := events.NewEnvelope("task.state_changed", corrID)
		change.Payload = &eventspb.EventEnvelope_TaskStateChanged{TaskStateChanged: &eventspb.TaskStateChanged{
			TaskId: current.ID, ProjectId: current.ProjectID, Key: current.Key(),
			FromState: current.State, ToState: updated.State, ActorId: caller.MemberID,
		}}
		return tx.AddEvent(ctx, change)
	})
	if err != nil {
		return nil, failed(ctx, "hand off task", err)
	}

	reply, err := s.taskReply(ctx, updated)
	if err != nil {
		return nil, err
	}
	return &trackerpb.HandoffResult{
		Task: reply,
		Handoff: &trackerpb.Handoff{
			Id: handoff.ID, FromMember: memberOrID(people, handoff.FromID), ToMember: memberOrID(people, handoff.ToID),
			Note: handoff.Note, CreatedAt: timestamppb.New(handoff.CreatedAt),
		},
	}, nil
}
