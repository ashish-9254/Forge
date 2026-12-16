package server

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

var errNoSuchMilestone = status.Error(codes.NotFound, "no such milestone")

// CreateMilestone is for admins and the project's mentors.
func (s *Server) CreateMilestone(ctx context.Context, req *trackerpb.CreateMilestoneRequest) (*trackerpb.Milestone, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	name, err := domain.CleanMilestoneName(req.GetName())
	if err != nil {
		return nil, invalidArgument(err)
	}
	due, _, err := dateFromProto(req.GetDueDate())
	if err != nil {
		return nil, err
	}
	project, err := s.manageableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}

	var created store.Milestone
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		m, err := tx.InsertMilestone(ctx, store.Milestone{ID: uuid.NewString(), ProjectID: project.ID, Name: name, DueDate: due})
		created = m
		return err
	})
	if errors.Is(err, store.ErrNameTaken) {
		return nil, status.Errorf(codes.AlreadyExists, "the project already has a milestone named %q", name)
	}
	if err != nil {
		return nil, failed(ctx, "create milestone", err)
	}
	return toMilestone(created), nil
}

// UpdateMilestone renames a milestone and/or changes its date. Only what is sent changes; an
// empty Date clears the date.
func (s *Server) UpdateMilestone(ctx context.Context, req *trackerpb.UpdateMilestoneRequest) (*trackerpb.Milestone, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the milestone id")
	if err != nil {
		return nil, err
	}
	var name *string
	if req.Name != nil {
		clean, err := domain.CleanMilestoneName(req.GetName())
		if err != nil {
			return nil, invalidArgument(err)
		}
		name = &clean
	}
	due, dueGiven, err := dateFromProto(req.GetDueDate())
	if err != nil {
		return nil, err
	}

	current, err := s.db.Store().FindMilestone(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoSuchMilestone
	}
	if err != nil {
		return nil, internal(ctx, "find milestone", err)
	}
	// Someone who cannot see the project gets the same answer as for a milestone that does not exist.
	if _, err := s.manageableProject(ctx, caller, current.ProjectID); err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, errNoSuchMilestone
		}
		return nil, err
	}
	var dueArg *string
	if dueGiven {
		dueArg = &due
	}
	if name == nil && dueArg == nil {
		return toMilestone(current), nil
	}

	var updated store.Milestone
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, current.ProjectID); err != nil {
			return err
		}
		m, err := tx.UpdateMilestone(ctx, id, name, dueArg)
		updated = m
		return err
	})
	switch {
	case errors.Is(err, store.ErrNameTaken):
		return nil, status.Error(codes.AlreadyExists, "the project already has a milestone with that name")
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchMilestone
	case err != nil:
		return nil, failed(ctx, "update milestone", err)
	}
	return toMilestone(updated), nil
}

// ListMilestones is open to admins and members of the project.
func (s *Server) ListMilestones(ctx context.Context, req *trackerpb.ListMilestonesRequest) (*trackerpb.ListMilestonesResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	project, err := s.visibleProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}
	list, err := s.db.Store().ListMilestones(ctx, project.ID)
	if err != nil {
		return nil, internal(ctx, "list milestones", err)
	}
	out := make([]*trackerpb.Milestone, 0, len(list))
	for _, m := range list {
		out = append(out, toMilestone(m))
	}
	return &trackerpb.ListMilestonesResponse{Milestones: out}, nil
}

func toMilestone(m store.Milestone) *trackerpb.Milestone {
	return &trackerpb.Milestone{
		Id: m.ID, ProjectId: m.ProjectID, Name: m.Name, DueDate: dateToProto(m.DueDate),
		TotalTasks: int32(m.TotalTasks), DoneTasks: int32(m.DoneTasks),
	}
}

// parseEntityID reads an id a caller sent. what names it in the message.
func parseEntityID(raw, what string) (string, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", status.Errorf(codes.InvalidArgument, "%s must be an id", what)
	}
	return id.String(), nil
}
