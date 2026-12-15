package server

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"tracker/auth"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

var errArchived = status.Error(codes.FailedPrecondition, "the project is archived and read-only")

// AddProjectMember is for admins, and for mentors of that project, with a normal login. The
// person's platform roles must allow the role. Only a person's first role on the project
// produces an event.
func (s *Server) AddProjectMember(ctx context.Context, req *trackerpb.AddProjectMemberRequest) (*trackerpb.ProjectMember, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireNormalLogin(caller); err != nil {
		return nil, err
	}
	role := roleText(req.GetRole())
	if role == "" {
		return nil, status.Error(codes.InvalidArgument, "role is required (mentor or developer)")
	}
	memberID, err := parseMemberID(req.GetMemberId())
	if err != nil {
		return nil, err
	}
	project, err := s.manageableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}

	// Identity is asked before the transaction starts, so no database lock is held during a network call.
	target, err := s.platformMember(ctx, memberID)
	if err != nil {
		return nil, err
	}
	if err := checkPlatformRole(target, role); err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	var added store.ProjectMember
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		held, err := tx.ProjectRoles(ctx, project.ID, memberID)
		if err != nil {
			return err
		}
		if !slices.Contains(held, role) {
			if err := tx.AddProjectMember(ctx, project.ID, memberID, role); err != nil {
				return err
			}
			if len(held) == 0 { // the person's first role here
				ev := events.NewEnvelope("project.member_added", corrID)
				ev.Payload = &eventspb.EventEnvelope_ProjectMemberAdded{ProjectMemberAdded: &eventspb.ProjectMemberAdded{
					ProjectId: project.ID, MemberId: memberID, Role: role,
				}}
				if err := tx.AddEvent(ctx, ev); err != nil {
					return err
				}
			}
		}
		rows, err := tx.ProjectMembers(ctx, project.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.MemberID == memberID && r.Role == role {
				added = r
			}
		}
		return nil
	})
	if err != nil {
		return nil, failed(ctx, "add project member", err)
	}
	out, err := s.toProjectMembers(ctx, []store.ProjectMember{added})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// RemoveProjectMember removes one role, or every role when none is given. The project lead
// and the last mentor cannot be removed. Only a person's last role produces an event.
func (s *Server) RemoveProjectMember(ctx context.Context, req *trackerpb.RemoveProjectMemberRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireNormalLogin(caller); err != nil {
		return nil, err
	}
	role := roleText(req.GetRole()) // empty means every role this person holds
	memberID, err := parseMemberID(req.GetMemberId())
	if err != nil {
		return nil, err
	}
	project, err := s.manageableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		current, err := lockActive(ctx, tx, project.ID)
		if err != nil {
			return err
		}
		rows, err := tx.ProjectMembers(ctx, project.ID)
		if err != nil {
			return err
		}
		held := rolesHeld(rows, memberID)
		if len(held) == 0 {
			return status.Error(codes.NotFound, "that person is not a member of this project")
		}
		remove := held
		if role != "" {
			if !slices.Contains(held, role) {
				return status.Errorf(codes.NotFound, "that person is not a %s of this project", role)
			}
			remove = []string{role}
		}
		if slices.Contains(remove, "mentor") {
			if memberID == current.LeadID {
				return status.Error(codes.FailedPrecondition, "the project lead cannot lose the mentor role; set a new lead first")
			}
			if countRole(rows, "mentor") <= 1 {
				return status.Error(codes.FailedPrecondition, "the last mentor cannot be removed; add another mentor first")
			}
		}
		if err := tx.RemoveProjectRoles(ctx, project.ID, memberID, remove); err != nil {
			return err
		}
		if len(remove) == len(held) { // the person's last role here
			ev := events.NewEnvelope("project.member_removed", corrID)
			ev.Payload = &eventspb.EventEnvelope_ProjectMemberRemoved{ProjectMemberRemoved: &eventspb.ProjectMemberRemoved{
				ProjectId: project.ID, MemberId: memberID, Role: eventRole(remove),
			}}
			return tx.AddEvent(ctx, ev)
		}
		return nil
	})
	if err != nil {
		return nil, failed(ctx, "remove project member", err)
	}
	return &emptypb.Empty{}, nil
}

// ListProjectMembers is open to admins and members of the project. A person with two roles
// appears twice, once per role.
func (s *Server) ListProjectMembers(ctx context.Context, req *trackerpb.ListProjectMembersRequest) (*trackerpb.ListProjectMembersResponse, error) {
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
	rows, err := s.db.Store().ProjectMembers(ctx, project.ID)
	if err != nil {
		return nil, internal(ctx, "list project members", err)
	}
	members, err := s.toProjectMembers(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListProjectMembersResponse{Members: members}, nil
}

// ---- helpers ----

func requireNormalLogin(c auth.Caller) error {
	if c.Scopes != nil {
		return status.Error(codes.PermissionDenied, "changing project members needs a normal login, not a scoped token")
	}
	return nil
}

// manageableProject finds a project the caller may change the members of: an admin, or a
// mentor of it. Someone who cannot see the project gets the same NotFound as for a missing one.
func (s *Server) manageableProject(ctx context.Context, caller auth.Caller, ref string) (store.Project, error) {
	project, err := s.visibleProject(ctx, caller, ref)
	if err != nil {
		return store.Project{}, err
	}
	if !caller.IsAdmin() {
		roles, err := s.db.Store().ProjectRoles(ctx, project.ID, caller.MemberID)
		if err != nil {
			return store.Project{}, internal(ctx, "read project roles", err)
		}
		if !slices.Contains(roles, "mentor") {
			return store.Project{}, status.Error(codes.PermissionDenied, "only admins and the project's mentors can change its members")
		}
	}
	if project.Status == "archived" {
		return store.Project{}, errArchived
	}
	return project, nil
}

// lockActive locks the project for this transaction and checks it is still active. It
// returns the project as it is now, with the lead as it is now.
func lockActive(ctx context.Context, tx *store.Store, projectID string) (store.Project, error) {
	if err := tx.LockProject(ctx, projectID); err != nil {
		return store.Project{}, err
	}
	p, err := tx.FindProject(ctx, projectID)
	if err != nil {
		return store.Project{}, err
	}
	if p.Status == "archived" {
		return store.Project{}, errArchived
	}
	return p, nil
}

// platformMember asks Identity for a member's full record, with their platform roles.
func (s *Server) platformMember(ctx context.Context, id string) (*identitypb.Member, error) {
	m, err := s.identity.Member(ctx, id)
	switch status.Code(err) {
	case codes.OK:
		return m, nil
	case codes.NotFound:
		return nil, status.Error(codes.InvalidArgument, "that person is not a member")
	case codes.Unavailable, codes.DeadlineExceeded:
		return nil, status.Error(codes.Unavailable, "cannot check the person's platform roles right now because Identity cannot be reached")
	}
	slog.Warn("could not check a member", "correlation_id", auth.CorrelationID(ctx), "error", err)
	return nil, status.Error(codes.Internal, "could not check the person's platform roles")
}

// checkPlatformRole enforces the ceiling: a project role needs the matching platform role.
func checkPlatformRole(m *identitypb.Member, role string) error {
	summary := m.GetSummary()
	if summary.GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT {
		return status.Error(codes.InvalidArgument, "bots cannot be project members")
	}
	if !summary.GetActive() {
		return status.Error(codes.InvalidArgument, "that member is not active")
	}
	need := identitypb.Role_ROLE_DEVELOPER
	if role == "mentor" {
		need = identitypb.Role_ROLE_MENTOR
	}
	if !slices.Contains(m.GetRoles(), need) {
		return status.Errorf(codes.InvalidArgument,
			"%s cannot be a %s here: their platform roles do not include %s", summary.GetDisplayName(), role, role)
	}
	return nil
}

func (s *Server) toProjectMembers(ctx context.Context, rows []store.ProjectMember) ([]*trackerpb.ProjectMember, error) {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.MemberID)
	}
	people, err := s.members.Resolve(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "resolve project members", err)
	}
	out := make([]*trackerpb.ProjectMember, 0, len(rows))
	for _, r := range rows {
		person := people[r.MemberID]
		if person == nil {
			person = &identitypb.MemberSummary{Id: r.MemberID} // not resolvable right now: the id is still known
		}
		out = append(out, &trackerpb.ProjectMember{
			Member: person, Role: roleProto(r.Role), AddedAt: timestamppb.New(r.AddedAt), FlagReason: r.FlagReason,
		})
	}
	return out, nil
}

func parseMemberID(raw string) (string, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", status.Error(codes.InvalidArgument, "member_id must be a member id")
	}
	return id.String(), nil
}

func rolesHeld(rows []store.ProjectMember, memberID string) []string {
	var roles []string
	for _, r := range rows {
		if r.MemberID == memberID {
			roles = append(roles, r.Role)
		}
	}
	return roles
}

func countRole(rows []store.ProjectMember, role string) int {
	n := 0
	for _, r := range rows {
		if r.Role == role {
			n++
		}
	}
	return n
}

// eventRole names the role in a project.member_removed event: the highest role removed.
func eventRole(removed []string) string {
	if slices.Contains(removed, "mentor") {
		return "mentor"
	}
	return "developer"
}

func roleText(r trackerpb.ProjectRole) string {
	switch r {
	case trackerpb.ProjectRole_PROJECT_ROLE_MENTOR:
		return "mentor"
	case trackerpb.ProjectRole_PROJECT_ROLE_DEVELOPER:
		return "developer"
	}
	return ""
}

func roleProto(s string) trackerpb.ProjectRole {
	switch s {
	case "mentor":
		return trackerpb.ProjectRole_PROJECT_ROLE_MENTOR
	case "developer":
		return trackerpb.ProjectRole_PROJECT_ROLE_DEVELOPER
	}
	return trackerpb.ProjectRole_PROJECT_ROLE_UNSPECIFIED
}

// failed passes a gRPC status error on as it is, and turns anything else into a logged internal error.
func failed(ctx context.Context, what string, err error) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	return internal(ctx, what, err)
}
