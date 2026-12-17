package server

import (
	"context"
	"errors"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"tracker/auth"
	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

var errNoSuchSubtask = status.Error(codes.NotFound, "no such checklist item")

// AddSubtask adds an item at the end of a task's checklist. Mentors, admins and the task's assignee may.
func (s *Server) AddSubtask(ctx context.Context, req *trackerpb.AddSubtaskRequest) (*trackerpb.Subtask, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	text, err := domain.CleanSubtaskText(req.GetText())
	if err != nil {
		return nil, invalidArgument(err)
	}
	ref, err := domain.ParseTaskRef(req.GetTask())
	if err != nil {
		return nil, invalidArgument(err)
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	if err := s.mayEditChecklist(ctx, caller, task); err != nil {
		return nil, err
	}

	var added store.Subtask
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		n, err := tx.CountSubtasks(ctx, task.ID)
		if err != nil {
			return err
		}
		if n >= domain.MaxSubtasks {
			return status.Errorf(codes.FailedPrecondition, "a task can have at most %d checklist items", domain.MaxSubtasks)
		}
		added, err = tx.AddSubtask(ctx, task.ID, text)
		return err
	})
	if err != nil {
		return nil, failed(ctx, "add checklist item", err)
	}
	return toSubtask(added), nil
}

// UpdateSubtask changes an item's text, done flag and/or position (counted from 1).
func (s *Server) UpdateSubtask(ctx context.Context, req *trackerpb.UpdateSubtaskRequest) (*trackerpb.Subtask, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	var text *string
	if req.Text != nil {
		clean, err := domain.CleanSubtaskText(req.GetText())
		if err != nil {
			return nil, invalidArgument(err)
		}
		text = &clean
	}
	if req.Position != nil && *req.Position < 1 {
		return nil, status.Error(codes.InvalidArgument, "position starts at 1")
	}
	item, task, err := s.checklistItem(ctx, caller, req.GetId())
	if err != nil {
		return nil, err
	}

	var result store.Subtask
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		if text != nil || req.Done != nil {
			if _, err := tx.UpdateSubtask(ctx, item.ID, text, req.Done); err != nil {
				return err
			}
		}
		if req.Position != nil {
			list, err := tx.Subtasks(ctx, task.ID)
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(list))
			for _, st := range list {
				ids = append(ids, st.ID)
			}
			if err := tx.SetSubtaskOrder(ctx, task.ID, domain.MoveItem(ids, item.ID, int(*req.Position))); err != nil {
				return err
			}
		}
		result, _, err = tx.FindSubtask(ctx, item.ID)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchSubtask
	case err != nil:
		return nil, failed(ctx, "update checklist item", err)
	}
	return toSubtask(result), nil
}

func (s *Server) DeleteSubtask(ctx context.Context, req *trackerpb.DeleteSubtaskRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	item, task, err := s.checklistItem(ctx, caller, req.GetId())
	if err != nil {
		return nil, err
	}
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		if err := tx.DeleteSubtask(ctx, item.ID); err != nil {
			return err
		}
		return tx.CloseSubtaskGaps(ctx, task.ID) // keep positions 1, 2, 3...
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchSubtask
	case err != nil:
		return nil, failed(ctx, "delete checklist item", err)
	}
	return &emptypb.Empty{}, nil
}

// checklistItem finds an item and its task, checking the caller may see and change it. Someone who
// cannot see the task gets the same answer as for an item that does not exist.
func (s *Server) checklistItem(ctx context.Context, caller auth.Caller, rawID string) (store.Subtask, store.Task, error) {
	id, err := parseEntityID(rawID, "the checklist item id")
	if err != nil {
		return store.Subtask{}, store.Task{}, err
	}
	item, taskID, err := s.db.Store().FindSubtask(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Subtask{}, store.Task{}, errNoSuchSubtask
	}
	if err != nil {
		return store.Subtask{}, store.Task{}, internal(ctx, "find checklist item", err)
	}
	task, err := s.visibleTask(ctx, caller, domain.TaskRef{ID: taskID})
	if status.Code(err) == codes.NotFound {
		return store.Subtask{}, store.Task{}, errNoSuchSubtask
	}
	if err != nil {
		return store.Subtask{}, store.Task{}, err
	}
	if err := s.mayEditChecklist(ctx, caller, task); err != nil {
		return store.Subtask{}, store.Task{}, err
	}
	return item, task, nil
}

func (s *Server) mayEditChecklist(ctx context.Context, caller auth.Caller, task store.Task) error {
	if caller.IsAdmin() || (task.AssigneeID != "" && task.AssigneeID == caller.MemberID) {
		return nil
	}
	roles, err := s.db.Store().ProjectRoles(ctx, task.ProjectID, caller.MemberID)
	if err != nil {
		return internal(ctx, "read project roles", err)
	}
	if slices.Contains(roles, "mentor") {
		return nil
	}
	return status.Error(codes.PermissionDenied, "only mentors, admins and the task's assignee can change its checklist")
}

func toSubtask(st store.Subtask) *trackerpb.Subtask {
	return &trackerpb.Subtask{Id: st.ID, Text: st.Text, Done: st.Done, Position: int32(st.Position)}
}
