package server

import (
	"context"
	"errors"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	"tracker/domain"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// UpdateProject is for admins with a normal login. Only the fields sent change, and only
// real changes are written. The change and its events are saved in one transaction.
func (s *Server) UpdateProject(ctx context.Context, req *trackerpb.UpdateProjectRequest) (*trackerpb.Project, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if !caller.IsAdmin() {
		return nil, status.Error(codes.PermissionDenied, "only admins can edit projects")
	}
	if caller.Scopes != nil {
		return nil, status.Error(codes.PermissionDenied, "editing a project needs a normal login, not a scoped token")
	}
	ref := strings.TrimSpace(req.GetProject())
	if ref == "" {
		return nil, status.Error(codes.InvalidArgument, "project is required")
	}
	changes := domain.ProjectChanges{
		Name: req.Name, Description: req.Description, GithubRepo: req.GithubRepo, LeadID: req.LeadId,
	}
	if req.Status != nil {
		text := statusText(*req.Status)
		if text == "" {
			return nil, status.Error(codes.InvalidArgument, "status must be active or archived")
		}
		changes.Status = &text
	}

	project, err := s.db.Store().FindProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoSuchProject
	}
	if err != nil {
		return nil, internal(ctx, "find project", err)
	}

	// Check the request against the project, and the new lead against Identity, before the
	// transaction starts, so no database lock is held during a network call.
	plan, err := domain.PlanProjectUpdate(stateOf(project), changes)
	if err != nil {
		return nil, planError(err)
	}
	checkedLead := ""
	if plan.LeadID != nil {
		if _, err := s.checkLead(ctx, *plan.LeadID); err != nil {
			return nil, err
		}
		checkedLead = *plan.LeadID
	}
	if plan.IsEmpty() {
		return s.projectReply(ctx, project)
	}

	corrID := auth.CorrelationID(ctx)
	result := project
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if err := tx.LockProject(ctx, project.ID); err != nil {
			return err
		}
		// Plan again on the locked row: someone may have changed the project in the meantime.
		current, err := tx.FindProject(ctx, project.ID)
		if err != nil {
			return err
		}
		plan, err := domain.PlanProjectUpdate(stateOf(current), changes)
		if err != nil {
			return planError(err)
		}
		result = current
		if plan.IsEmpty() {
			return nil
		}
		if plan.LeadID != nil && *plan.LeadID != checkedLead {
			return status.Error(codes.Aborted, "the project changed while it was being edited; try again")
		}

		updated, err := tx.UpdateProject(ctx, current.ID, store.ProjectUpdate{
			Name: plan.Name, Description: plan.Description, GithubRepo: plan.GithubRepo,
			LeadID: plan.LeadID, Status: plan.Status,
		})
		if err != nil {
			return err
		}
		result = updated

		if plan.Name != nil || plan.Status != nil { // all that Chat needs to rename or archive its room
			ev := events.NewEnvelope("project.updated", corrID)
			ev.Payload = &eventspb.EventEnvelope_ProjectUpdated{ProjectUpdated: &eventspb.ProjectUpdated{
				ProjectId: updated.ID, Key: updated.Key, Name: updated.Name, Status: updated.Status,
			}}
			if err := tx.AddEvent(ctx, ev); err != nil {
				return err
			}
		}
		if plan.LeadID != nil {
			return makeMentor(ctx, tx, updated.ID, *plan.LeadID, corrID)
		}
		return nil
	})
	switch {
	case errors.Is(err, store.ErrRepoTaken):
		return nil, status.Error(codes.AlreadyExists, "that repository is already linked to another project")
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchProject
	case err != nil:
		return nil, failed(ctx, "update project", err)
	}
	return s.projectReply(ctx, result)
}

// makeMentor makes sure the new lead is a Mentor on the project. Only a person's first role
// on the project produces an event.
func makeMentor(ctx context.Context, tx *store.Store, projectID, memberID, corrID string) error {
	held, err := tx.ProjectRoles(ctx, projectID, memberID)
	if err != nil {
		return err
	}
	if slices.Contains(held, "mentor") {
		return nil
	}
	if err := tx.AddProjectMember(ctx, projectID, memberID, "mentor"); err != nil {
		return err
	}
	if len(held) > 0 {
		return nil
	}
	ev := events.NewEnvelope("project.member_added", corrID)
	ev.Payload = &eventspb.EventEnvelope_ProjectMemberAdded{ProjectMemberAdded: &eventspb.ProjectMemberAdded{
		ProjectId: projectID, MemberId: memberID, Role: "mentor",
	}}
	return tx.AddEvent(ctx, ev)
}

func (s *Server) projectReply(ctx context.Context, p store.Project) (*trackerpb.Project, error) {
	projects, err := s.toProjects(ctx, []store.Project{p})
	if err != nil {
		return nil, err
	}
	return projects[0], nil
}

func stateOf(p store.Project) domain.ProjectState {
	return domain.ProjectState{
		Name: p.Name, Description: p.Description, GithubRepo: p.GithubRepo, LeadID: p.LeadID, Status: p.Status,
	}
}

// planError turns a rule failure into the matching gRPC status. Anything else is passed on as it is.
func planError(err error) error {
	var invalid *domain.ValidationError
	var rule *domain.RuleError
	switch {
	case errors.As(err, &invalid):
		return status.Error(codes.InvalidArgument, invalid.Message)
	case errors.As(err, &rule):
		return status.Error(codes.FailedPrecondition, rule.Message)
	}
	return err
}
