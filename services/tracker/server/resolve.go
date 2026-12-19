package server

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// ResolveTaskKey turns a key like CHK-142 into a pointer to the task. Chat calls it with the
// sender's own token, so only keys of projects that person belongs to resolve.
func (s *Server) ResolveTaskKey(ctx context.Context, req *trackerpb.ResolveTaskKeyRequest) (*trackerpb.TaskRef, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	ref, err := domain.ParseTaskRef(req.GetKey())
	if err != nil {
		return nil, invalidArgument(err)
	}
	if ref.ID != "" {
		return nil, status.Error(codes.InvalidArgument, "a key like CHK-142 is required, not an id")
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	return toTaskRef(store.TaskLink{ID: task.ID, Key: task.Key(), Title: task.Title, State: task.State}), nil
}
