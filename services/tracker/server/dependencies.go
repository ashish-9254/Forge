package server

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"tracker/auth"
	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// AddDependency says that one task must finish before another can. Mentors on the project and
// admins may. Both tasks must be in the same project, and the link must not make a loop.
func (s *Server) AddDependency(ctx context.Context, req *trackerpb.DependencyRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	blocker, waiting, err := s.dependencyPair(ctx, caller, req)
	if err != nil {
		return nil, err
	}
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, blocker.ProjectID); err != nil {
			return err
		}
		edges, err := tx.ProjectDependencies(ctx, blocker.ProjectID)
		if err != nil {
			return err
		}
		if domain.WouldCycle(edges, blocker.ID, waiting.ID) {
			return status.Errorf(codes.FailedPrecondition,
				"%s already waits for %s, directly or through other tasks, so this would make a loop", blocker.Key(), waiting.Key())
		}
		added, err := tx.AddDependency(ctx, blocker.ID, waiting.ID)
		if err != nil || !added {
			return err
		}
		return tx.AddTimelineEntry(ctx, store.TimelineEntry{
			TaskID: waiting.ID, ActorID: caller.MemberID, Type: "dependency_added", Data: map[string]any{"blocker": blocker.Key()},
		})
	})
	if err != nil {
		return nil, failed(ctx, "add dependency", err)
	}
	return &emptypb.Empty{}, nil
}

// RemoveDependency removes a link. Removing one that does not exist is fine.
func (s *Server) RemoveDependency(ctx context.Context, req *trackerpb.DependencyRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	blocker, waiting, err := s.dependencyPair(ctx, caller, req)
	if err != nil {
		return nil, err
	}
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, blocker.ProjectID); err != nil {
			return err
		}
		removed, err := tx.RemoveDependency(ctx, blocker.ID, waiting.ID)
		if err != nil || !removed {
			return err
		}
		return tx.AddTimelineEntry(ctx, store.TimelineEntry{
			TaskID: waiting.ID, ActorID: caller.MemberID, Type: "dependency_removed", Data: map[string]any{"blocker": blocker.Key()},
		})
	})
	if err != nil {
		return nil, failed(ctx, "remove dependency", err)
	}
	return &emptypb.Empty{}, nil
}

// dependencyPair resolves both tasks. The caller must be able to see both, so a task in a project
// they cannot see looks the same as one that does not exist.
func (s *Server) dependencyPair(ctx context.Context, caller auth.Caller, req *trackerpb.DependencyRequest) (store.Task, store.Task, error) {
	refs := make([]domain.TaskRef, 2)
	for i, raw := range []string{req.GetBlocker(), req.GetBlocked()} {
		ref, err := domain.ParseTaskRef(raw)
		if err != nil {
			return store.Task{}, store.Task{}, invalidArgument(err)
		}
		refs[i] = ref
	}
	blocker, err := s.visibleTask(ctx, caller, refs[0])
	if err != nil {
		return store.Task{}, store.Task{}, err
	}
	waiting, err := s.visibleTask(ctx, caller, refs[1])
	if err != nil {
		return store.Task{}, store.Task{}, err
	}
	if blocker.ID == waiting.ID {
		return store.Task{}, store.Task{}, status.Error(codes.InvalidArgument, "a task cannot block itself")
	}
	if blocker.ProjectID != waiting.ProjectID {
		return store.Task{}, store.Task{}, status.Error(codes.InvalidArgument, "dependencies stay within one project")
	}
	if _, err := s.manageableProject(ctx, caller, blocker.ProjectID); err != nil {
		return store.Task{}, store.Task{}, err
	}
	return blocker, waiting, nil
}
