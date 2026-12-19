package server

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	"tracker/domain"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// GetAcceptanceCriteria returns a task's title and acceptance criteria to the GitHub review job.
// Callers are a Mentor on the project, an Admin, or a bot whose token carries tasks:read. A bot is
// never a project member, so this is the only thing it can read. The repository must be given and
// must be the project's, otherwise the answer is the same NotFound as for a missing task.
func (s *Server) GetAcceptanceCriteria(ctx context.Context, req *trackerpb.GetAcceptanceCriteriaRequest) (*trackerpb.AcceptanceCriteria, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	ref, err := domain.ParseTaskRef(req.GetTask())
	if err != nil {
		return nil, invalidArgument(err)
	}
	repo := strings.TrimSpace(req.GetGithubRepo())
	if repo == "" {
		return nil, status.Error(codes.InvalidArgument, "github_repo is required")
	}
	task, err := s.taskForCriteria(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	project, err := s.db.Store().FindProject(ctx, task.ProjectID)
	if err != nil {
		return nil, internal(ctx, "find project", err)
	}
	if !domain.SameRepo(repo, project.GithubRepo) {
		return nil, errNoSuchTask // the same answer as for a missing task
	}
	return &trackerpb.AcceptanceCriteria{Key: task.Key(), Title: task.Title, AcceptanceCriteria: task.AcceptanceCriteria}, nil
}

// taskForCriteria finds the task for whoever is allowed to ask: a bot (by its kind in the member
// cache) reaches it by key alone, anyone else must be an Admin or a Mentor on the project.
func (s *Server) taskForCriteria(ctx context.Context, caller auth.Caller, ref domain.TaskRef) (store.Task, error) {
	people, err := s.members.Resolve(ctx, []string{caller.MemberID})
	if err != nil {
		return store.Task{}, internal(ctx, "resolve caller", err)
	}
	if people[caller.MemberID].GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT {
		return s.taskByRef(ctx, ref)
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return store.Task{}, err
	}
	actor, err := actorOn(ctx, s.db.Store(), caller, task.ProjectID)
	if err != nil {
		return store.Task{}, internal(ctx, "read project roles", err)
	}
	if !actor.IsAdmin && !actor.IsMentor {
		return store.Task{}, status.Error(codes.PermissionDenied, "only mentors and admins can read acceptance criteria")
	}
	return task, nil
}

// taskByRef finds a task by id or key without checking who is asking. Use it only after the
// caller has been checked some other way.
func (s *Server) taskByRef(ctx context.Context, ref domain.TaskRef) (store.Task, error) {
	st := s.db.Store()
	var task store.Task
	var err error
	if ref.ID != "" {
		task, err = st.FindTaskByID(ctx, ref.ID)
	} else {
		task, err = st.FindTaskByKey(ctx, ref.ProjectKey, ref.Number)
	}
	if errors.Is(err, store.ErrNotFound) {
		return store.Task{}, errNoSuchTask
	}
	if err != nil {
		return store.Task{}, internal(ctx, "find task", err)
	}
	return task, nil
}
