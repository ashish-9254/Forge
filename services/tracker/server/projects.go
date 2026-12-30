package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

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

// CreateProject is for admins with a normal login. The project, its events, and the
// lead's Mentor membership are saved in one transaction.
func (s *Server) CreateProject(ctx context.Context, req *trackerpb.CreateProjectRequest) (*trackerpb.Project, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if !caller.IsAdmin() {
		return nil, status.Error(codes.PermissionDenied, "only admins can create projects")
	}
	if caller.Scopes != nil {
		return nil, status.Error(codes.PermissionDenied, "creating a project needs a normal login, not a scoped token")
	}
	in, err := domain.ValidateNewProject(domain.NewProject{
		Key: req.GetKey(), Name: req.GetName(), Description: req.GetDescription(),
		GithubRepo: req.GetGithubRepo(), LeadID: req.GetLeadId(),
	})
	if err != nil {
		return nil, invalidArgument(err)
	}

	var lead *identitypb.MemberSummary
	if in.LeadID != "" {
		if lead, err = s.checkLead(ctx, in.LeadID); err != nil {
			return nil, err
		}
	}

	project := store.Project{
		ID: uuid.NewString(), Key: in.Key, Name: in.Name, Description: in.Description,
		GithubRepo: in.GithubRepo, LeadID: in.LeadID,
	}
	corrID := auth.CorrelationID(ctx)
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		saved, err := tx.InsertProject(ctx, project)
		if err != nil {
			return err
		}
		project = saved

		created := events.NewEnvelope("project.created", corrID)
		created.Payload = &eventspb.EventEnvelope_ProjectCreated{ProjectCreated: &eventspb.ProjectCreated{
			ProjectId: project.ID, Key: project.Key, Name: project.Name,
		}}
		if err := tx.AddEvent(ctx, created); err != nil {
			return err
		}
		if project.LeadID == "" {
			return nil
		}

		// The lead is a Mentor on the project from the start.
		if err := tx.AddProjectMember(ctx, project.ID, project.LeadID, "mentor"); err != nil {
			return err
		}
		added := events.NewEnvelope("project.member_added", corrID)
		added.Payload = &eventspb.EventEnvelope_ProjectMemberAdded{ProjectMemberAdded: &eventspb.ProjectMemberAdded{
			ProjectId: project.ID, MemberId: project.LeadID, Role: "mentor",
		}}
		return tx.AddEvent(ctx, added)
	})
	switch {
	case errors.Is(err, store.ErrKeyTaken):
		return nil, status.Errorf(codes.AlreadyExists, "the key %s is already used by another project", project.Key)
	case errors.Is(err, store.ErrRepoTaken):
		return nil, status.Errorf(codes.AlreadyExists, "the repository %s is already linked to another project", project.GithubRepo)
	case err != nil:
		return nil, internal(ctx, "create project", err)
	}

	people := map[string]*identitypb.MemberSummary{}
	if lead != nil {
		people[lead.GetId()] = lead
	}
	return toProject(project, people), nil
}

// GetProject returns a project (by id or key) to an admin or a member of it. Anyone else gets
// the same NotFound as for a project that does not exist.
func (s *Server) GetProject(ctx context.Context, req *trackerpb.GetProjectRequest) (*trackerpb.Project, error) {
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
	projects, err := s.toProjects(ctx, []store.Project{project})
	if err != nil {
		return nil, err
	}
	return projects[0], nil
}

// ListProjects returns every project to an admin, and only their own projects to anyone else.
func (s *Server) ListProjects(ctx context.Context, req *trackerpb.ListProjectsRequest) (*trackerpb.ListProjectsResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	all, err := s.seesAll(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := s.db.Store().ListProjects(ctx, caller.MemberID, all, statusText(req.GetStatus()))
	if err != nil {
		return nil, internal(ctx, "list projects", err)
	}
	projects, err := s.toProjects(ctx, list)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListProjectsResponse{Projects: projects}, nil
}

// checkLead makes sure the person can lead a project: an active, human Mentor. The answer
// comes from Identity, because platform roles live there.
func (s *Server) checkLead(ctx context.Context, id string) (*identitypb.MemberSummary, error) {
	m, err := s.identity.Member(ctx, id)
	switch status.Code(err) {
	case codes.OK:
	case codes.NotFound:
		return nil, status.Error(codes.InvalidArgument, "the lead is not a member")
	case codes.Unavailable, codes.DeadlineExceeded:
		return nil, status.Error(codes.Unavailable, "cannot check the lead's roles right now because Identity cannot be reached")
	default:
		slog.Warn("could not check the lead", "correlation_id", auth.CorrelationID(ctx), "error", err)
		return nil, status.Error(codes.Internal, "could not check the lead's roles")
	}
	summary := m.GetSummary()
	switch {
	case summary.GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT:
		return nil, status.Error(codes.InvalidArgument, "the lead must be a person, not a bot")
	case !summary.GetActive():
		return nil, status.Error(codes.InvalidArgument, "the lead is not an active member")
	case !slices.Contains(m.GetRoles(), identitypb.Role_ROLE_MENTOR):
		return nil, status.Error(codes.InvalidArgument, "the lead must be a Mentor")
	}
	return summary, nil
}

// visibleProject finds a project and checks the caller may see it.
func (s *Server) visibleProject(ctx context.Context, caller auth.Caller, ref string) (store.Project, error) {
	if strings.TrimSpace(ref) == "" {
		return store.Project{}, status.Error(codes.InvalidArgument, "project is required")
	}
	st := s.db.Store()
	project, err := st.FindProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return store.Project{}, errNoSuchProject
	}
	if err != nil {
		return store.Project{}, internal(ctx, "find project", err)
	}
	if caller.IsAdmin() {
		return project, nil
	}
	roles, err := st.ProjectRoles(ctx, project.ID, caller.MemberID)
	if err != nil {
		return store.Project{}, internal(ctx, "read project roles", err)
	}
	if len(roles) == 0 {
		return store.Project{}, errNoSuchProject // the same answer as for a missing project
	}
	return project, nil
}

var errNoSuchProject = status.Error(codes.NotFound, "no such project")

func invalidArgument(err error) error {
	var v *domain.ValidationError
	if errors.As(err, &v) {
		return status.Error(codes.InvalidArgument, v.Message)
	}
	return status.Error(codes.InvalidArgument, err.Error())
}

// toProjects converts projects and fills in their leads, from the cache first.
func (s *Server) toProjects(ctx context.Context, list []store.Project) ([]*trackerpb.Project, error) {
	var leadIDs []string
	for _, p := range list {
		if p.LeadID != "" {
			leadIDs = append(leadIDs, p.LeadID)
		}
	}
	people, err := s.members.Resolve(ctx, leadIDs)
	if err != nil {
		return nil, internal(ctx, "resolve project leads", err)
	}
	out := make([]*trackerpb.Project, 0, len(list))
	for _, p := range list {
		out = append(out, toProject(p, people))
	}
	return out, nil
}

func toProject(p store.Project, people map[string]*identitypb.MemberSummary) *trackerpb.Project {
	out := &trackerpb.Project{
		Id: p.ID, Key: p.Key, Name: p.Name, Description: p.Description, GithubRepo: p.GithubRepo,
		Status:    statusProto(p.Status),
		CreatedAt: timestamppb.New(p.CreatedAt),
		UpdatedAt: timestamppb.New(p.UpdatedAt),
	}
	if p.LeadID != "" {
		out.Lead = people[p.LeadID]
		if out.Lead == nil {
			// Not resolvable right now (not cached, Identity unreachable): the id is still known.
			out.Lead = &identitypb.MemberSummary{Id: p.LeadID}
		}
	}
	return out
}

func statusText(s trackerpb.ProjectStatus) string {
	switch s {
	case trackerpb.ProjectStatus_PROJECT_STATUS_ACTIVE:
		return "active"
	case trackerpb.ProjectStatus_PROJECT_STATUS_ARCHIVED:
		return "archived"
	}
	return ""
}

func statusProto(s string) trackerpb.ProjectStatus {
	switch s {
	case "active":
		return trackerpb.ProjectStatus_PROJECT_STATUS_ACTIVE
	case "archived":
		return trackerpb.ProjectStatus_PROJECT_STATUS_ARCHIVED
	}
	return trackerpb.ProjectStatus_PROJECT_STATUS_UNSPECIFIED
}
