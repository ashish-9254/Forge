package server

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"tracker/auth"
	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

var errNoSuchLabel = status.Error(codes.NotFound, "no such label")

// CreateLabel is for admins and the project's mentors.
func (s *Server) CreateLabel(ctx context.Context, req *trackerpb.CreateLabelRequest) (*trackerpb.Label, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	name, err := domain.CleanLabelName(req.GetName())
	if err != nil {
		return nil, invalidArgument(err)
	}
	color, err := domain.CleanColor(req.GetColor())
	if err != nil {
		return nil, invalidArgument(err)
	}
	project, err := s.manageableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}

	var created store.Label
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		l, err := tx.InsertLabel(ctx, store.Label{ID: uuid.NewString(), ProjectID: project.ID, Name: name, Color: color})
		created = l
		return err
	})
	if errors.Is(err, store.ErrNameTaken) {
		return nil, status.Errorf(codes.AlreadyExists, "the project already has a label named %q", name)
	}
	if err != nil {
		return nil, failed(ctx, "create label", err)
	}
	return toLabel(created), nil
}

// UpdateLabel renames a label and/or changes its color. Only what is sent changes; an empty color clears it.
func (s *Server) UpdateLabel(ctx context.Context, req *trackerpb.UpdateLabelRequest) (*trackerpb.Label, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the label id")
	if err != nil {
		return nil, err
	}
	var name, color *string
	if req.Name != nil {
		clean, err := domain.CleanLabelName(req.GetName())
		if err != nil {
			return nil, invalidArgument(err)
		}
		name = &clean
	}
	if req.Color != nil {
		clean, err := domain.CleanColor(req.GetColor())
		if err != nil {
			return nil, invalidArgument(err)
		}
		color = &clean
	}

	current, err := s.manageableLabel(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	if name == nil && color == nil {
		return toLabel(current), nil
	}

	var updated store.Label
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, current.ProjectID); err != nil {
			return err
		}
		l, err := tx.UpdateLabel(ctx, id, name, color)
		updated = l
		return err
	})
	switch {
	case errors.Is(err, store.ErrNameTaken):
		return nil, status.Error(codes.AlreadyExists, "the project already has a label with that name")
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchLabel
	case err != nil:
		return nil, failed(ctx, "update label", err)
	}
	return toLabel(updated), nil
}

// DeleteLabel removes a label and takes it off every task that has it.
func (s *Server) DeleteLabel(ctx context.Context, req *trackerpb.DeleteLabelRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the label id")
	if err != nil {
		return nil, err
	}
	current, err := s.manageableLabel(ctx, caller, id)
	if err != nil {
		return nil, err
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, current.ProjectID); err != nil {
			return err
		}
		return tx.DeleteLabel(ctx, id)
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchLabel
	case err != nil:
		return nil, failed(ctx, "delete label", err)
	}
	return &emptypb.Empty{}, nil
}

// ListLabels is open to admins and members of the project.
func (s *Server) ListLabels(ctx context.Context, req *trackerpb.ListLabelsRequest) (*trackerpb.ListLabelsResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	project, err := s.readableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}
	list, err := s.db.Store().ListLabels(ctx, project.ID)
	if err != nil {
		return nil, internal(ctx, "list labels", err)
	}
	out := make([]*trackerpb.Label, 0, len(list))
	for _, l := range list {
		out = append(out, toLabel(l))
	}
	return &trackerpb.ListLabelsResponse{Labels: out}, nil
}

// manageableLabel finds a label the caller may change. Someone who cannot see its project gets
// the same answer as for a label that does not exist.
func (s *Server) manageableLabel(ctx context.Context, caller auth.Caller, id string) (store.Label, error) {
	label, err := s.db.Store().FindLabel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Label{}, errNoSuchLabel
	}
	if err != nil {
		return store.Label{}, internal(ctx, "find label", err)
	}
	if _, err := s.manageableProject(ctx, caller, label.ProjectID); err != nil {
		if status.Code(err) == codes.NotFound {
			return store.Label{}, errNoSuchLabel
		}
		return store.Label{}, err
	}
	return label, nil
}

func toLabel(l store.Label) *trackerpb.Label {
	return &trackerpb.Label{Id: l.ID, ProjectId: l.ProjectID, Name: l.Name, Color: l.Color}
}
