package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"tracker/auth"
	"tracker/domain"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

const (
	maxRunJSONBytes = 256 * 1024
	maxToolCalls    = 500
	maxRunTrigger   = 200
	maxRunError     = 2000
)

var errNoSuchRun = status.Error(codes.NotFound, "no such agent run")

// requireAgent lets only an agent through: a bot member whose token explicitly carries agents:log.
// A normal login token has no scopes, so even a bot's unscoped token does not count.
func (s *Server) requireAgent(ctx context.Context, caller auth.Caller) error {
	denied := status.Error(codes.PermissionDenied, "only an agent token with the agents:log scope can write run logs")
	if !slices.Contains(caller.Scopes, "agents:log") {
		return denied
	}
	people, err := s.members.Resolve(ctx, []string{caller.MemberID})
	if err != nil {
		return internal(ctx, "resolve agent", err)
	}
	if people[caller.MemberID].GetKind() != identitypb.MemberKind_MEMBER_KIND_BOT {
		return denied
	}
	return nil
}

// StartAgentRun logs the start of a run. It belongs to a project, given directly or through its
// task, and is refused in an archived project.
func (s *Server) StartAgentRun(ctx context.Context, req *trackerpb.StartAgentRunRequest) (*trackerpb.AgentRun, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireAgent(ctx, caller); err != nil {
		return nil, err
	}
	agent := agentKindText(req.GetAgent())
	if agent == "" {
		return nil, status.Error(codes.InvalidArgument, "agent is required")
	}
	trigger := strings.TrimSpace(req.GetTrigger())
	if utf8.RuneCountInString(trigger) > maxRunTrigger {
		return nil, status.Errorf(codes.InvalidArgument, "trigger can be at most %d characters", maxRunTrigger)
	}
	input, err := runObject(req.GetInput(), "input")
	if err != nil {
		return nil, err
	}
	if err := s.refuseRepeat(ctx, agent, caller.MemberID, trigger); err != nil {
		return nil, err
	}
	project, taskID, err := s.runScope(ctx, req.GetTask(), req.GetProject())
	if err != nil {
		return nil, err
	}

	var run store.AgentRun
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		var err error
		run, err = tx.InsertAgentRun(ctx, store.AgentRun{
			ID: uuid.NewString(), Agent: agent, BotID: caller.MemberID, TaskID: taskID, ProjectID: project.ID,
			Trigger: trigger, CorrelationID: auth.CorrelationID(ctx), Input: input,
		})
		return err
	})
	if err != nil {
		return nil, failed(ctx, "start agent run", err)
	}
	return s.oneAgentRun(ctx, run, nil)
}

// RecordToolCall logs one tool call of a running agent run. Only the agent that started the run may.
func (s *Server) RecordToolCall(ctx context.Context, req *trackerpb.RecordToolCallRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireAgent(ctx, caller); err != nil {
		return nil, err
	}
	runID, err := parseEntityID(req.GetRunId(), "the run id")
	if err != nil {
		return nil, err
	}
	tool := strings.TrimSpace(req.GetTool())
	if tool == "" || utf8.RuneCountInString(tool) > 100 {
		return nil, status.Error(codes.InvalidArgument, "tool is required and at most 100 characters")
	}
	outcome := strings.TrimSpace(req.GetStatus())
	if outcome == "" {
		outcome = "ok"
	}
	if outcome != "ok" && outcome != "error" {
		return nil, status.Error(codes.InvalidArgument, "status must be ok or error")
	}
	args, err := runObject(req.GetArgs(), "args")
	if err != nil {
		return nil, err
	}
	result, err := runObject(req.GetResult(), "result")
	if err != nil {
		return nil, err
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		run, err := tx.FindAgentRunForUpdate(ctx, runID)
		if err != nil {
			return err
		}
		if err := ownRunningRun(run, caller); err != nil {
			return err
		}
		_, err = tx.AddToolCall(ctx, run.ID, store.ToolCall{Tool: tool, Status: outcome, Args: args, Result: result}, maxToolCalls)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchRun
	case errors.Is(err, store.ErrTooManyToolCalls):
		return nil, status.Errorf(codes.FailedPrecondition, "a run can log at most %d tool calls", maxToolCalls)
	case err != nil:
		return nil, failed(ctx, "record tool call", err)
	}
	return &emptypb.Empty{}, nil
}

// FinishAgentRun closes a running run as succeeded or failed. Only the agent that started it may.
func (s *Server) FinishAgentRun(ctx context.Context, req *trackerpb.FinishAgentRunRequest) (*trackerpb.AgentRun, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireAgent(ctx, caller); err != nil {
		return nil, err
	}
	runID, err := parseEntityID(req.GetRunId(), "the run id")
	if err != nil {
		return nil, err
	}
	outcome := runStatusText(req.GetStatus())
	if outcome != "succeeded" && outcome != "failed" {
		return nil, status.Error(codes.InvalidArgument, "status must be succeeded or failed")
	}
	errText := strings.TrimSpace(req.GetError())
	if errText != "" && outcome != "failed" {
		return nil, status.Error(codes.InvalidArgument, "error can only be set on a failed run")
	}
	if utf8.RuneCountInString(errText) > maxRunError {
		return nil, status.Errorf(codes.InvalidArgument, "error can be at most %d characters", maxRunError)
	}
	output, err := runObject(req.GetOutput(), "output")
	if err != nil {
		return nil, err
	}

	var finished store.AgentRun
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		run, err := tx.FindAgentRunForUpdate(ctx, runID)
		if err != nil {
			return err
		}
		if err := ownRunningRun(run, caller); err != nil {
			return err
		}
		if err := tx.FinishAgentRun(ctx, run.ID, outcome, output, errText); err != nil {
			return err
		}
		finished, err = tx.FindAgentRun(ctx, run.ID)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchRun
	case err != nil:
		return nil, failed(ctx, "finish agent run", err)
	}
	return s.oneAgentRun(ctx, finished, nil)
}

// GetAgentRun returns a run with all its tool calls, to a Mentor on its project or an Admin.
// Anyone else gets the same NotFound as for a run that does not exist.
func (s *Server) GetAgentRun(ctx context.Context, req *trackerpb.GetAgentRunRequest) (*trackerpb.AgentRun, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the run id")
	if err != nil {
		return nil, err
	}
	run, err := s.db.Store().FindAgentRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoSuchRun
	}
	if err != nil {
		return nil, internal(ctx, "find agent run", err)
	}
	allowed, err := s.mayReadRun(ctx, caller, run.ProjectID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errNoSuchRun
	}
	calls, err := s.db.Store().ToolCallsOf(ctx, run.ID)
	if err != nil {
		return nil, internal(ctx, "read tool calls", err)
	}
	return s.oneAgentRun(ctx, run, calls)
}

// ListAgentRuns lists runs, newest first, filtered by agent, task and project. A caller sees the
// runs of the projects they mentor (an Admin sees all). Naming a project or task they cannot see
// gives NotFound.
func (s *Server) ListAgentRuns(ctx context.Context, req *trackerpb.ListAgentRunsRequest) (*trackerpb.ListAgentRunsResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	limit, err := pageLimit(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	var before *store.TimelineCursor
	if token := req.GetPageToken(); token != "" {
		cursor, err := decodeTimelineCursor(token)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "page_token is not valid")
		}
		before = &cursor
	}

	filter := store.AgentRunFilter{Agent: agentKindText(req.GetAgent()), Before: before, Limit: limit + 1}
	if caller.IsAdmin() {
		filter.AllProjects = true
	} else if filter.ProjectIDs, err = s.db.Store().MentorProjectIDs(ctx, caller.MemberID); err != nil {
		return nil, internal(ctx, "list mentored projects", err)
	}
	projectID := ""
	if ref := strings.TrimSpace(req.GetProject()); ref != "" {
		project, err := s.visibleProject(ctx, caller, ref)
		if err != nil {
			return nil, err
		}
		allowed, err := s.mayReadRun(ctx, caller, project.ID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errNoSuchProject
		}
		projectID = project.ID
		filter.AllProjects, filter.ProjectIDs = false, []string{project.ID}
	}
	if ref := strings.TrimSpace(req.GetTask()); ref != "" {
		parsed, err := domain.ParseTaskRef(ref)
		if err != nil {
			return nil, invalidArgument(err)
		}
		task, err := s.visibleTask(ctx, caller, parsed)
		if err != nil {
			return nil, err
		}
		allowed, err := s.mayReadRun(ctx, caller, task.ProjectID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errNoSuchTask
		}
		if projectID != "" && projectID != task.ProjectID {
			return nil, status.Error(codes.InvalidArgument, "the task is not in that project")
		}
		filter.TaskID = task.ID
	}

	rows, err := s.db.Store().ListAgentRuns(ctx, filter)
	if err != nil {
		return nil, internal(ctx, "list agent runs", err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeTimelineCursor(store.TimelineRow{ID: last.ID, CreatedAt: last.StartedAt}) // the same (time, id) cursor
	}
	out, err := s.toAgentRuns(ctx, rows, nil)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListAgentRunsResponse{Runs: out, NextPageToken: next}, nil
}

// mayReadRun says whether the caller may read run traces of a project: an Admin, or a Mentor on it.
func (s *Server) mayReadRun(ctx context.Context, caller auth.Caller, projectID string) (bool, error) {
	if projectID == "" {
		return caller.IsAdmin(), nil
	}
	return s.mayReadInternal(ctx, caller, projectID)
}

// ownRunningRun makes sure the caller is the agent that started the run and that it is still running.
func ownRunningRun(run store.AgentRun, caller auth.Caller) error {
	if run.BotID != caller.MemberID {
		return status.Error(codes.PermissionDenied, "only the agent that started a run can add to it")
	}
	if run.Status != "running" {
		return status.Error(codes.FailedPrecondition, "the run is already finished")
	}
	return nil
}

// runScope finds the project of a new run, and its task if it has one, without checking who is
// asking: an agent is never a project member.
func (s *Server) runScope(ctx context.Context, taskRef, projectRef string) (store.Project, string, error) {
	st := s.db.Store()
	taskRef, projectRef = strings.TrimSpace(taskRef), strings.TrimSpace(projectRef)
	findProject := func(ref string) (store.Project, error) {
		project, err := st.FindProject(ctx, ref)
		if errors.Is(err, store.ErrNotFound) {
			return store.Project{}, errNoSuchProject
		}
		if err != nil {
			return store.Project{}, internal(ctx, "find project", err)
		}
		return project, nil
	}
	switch {
	case taskRef != "":
		parsed, err := domain.ParseTaskRef(taskRef)
		if err != nil {
			return store.Project{}, "", invalidArgument(err)
		}
		task, err := s.taskByRef(ctx, parsed)
		if err != nil {
			return store.Project{}, "", err
		}
		project, err := findProject(task.ProjectID)
		if err != nil {
			return store.Project{}, "", err
		}
		if projectRef != "" {
			named, err := findProject(projectRef)
			if err != nil {
				return store.Project{}, "", err
			}
			if named.ID != project.ID {
				return store.Project{}, "", status.Error(codes.InvalidArgument, "the task is not in that project")
			}
		}
		return project, task.ID, nil
	case projectRef != "":
		project, err := findProject(projectRef)
		return project, "", err
	}
	return store.Project{}, "", status.Error(codes.InvalidArgument, "a task or a project is required")
}

// runObject turns a Struct into the map that is stored, refusing one that is too large.
func runObject(st *structpb.Struct, what string) (map[string]any, error) {
	if st == nil {
		return nil, nil
	}
	m := st.AsMap()
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%s is not valid JSON", what)
	}
	if len(raw) > maxRunJSONBytes {
		return nil, status.Errorf(codes.InvalidArgument, "%s is too large (at most %d KB)", what, maxRunJSONBytes/1024)
	}
	return m, nil
}

func toStruct(ctx context.Context, m map[string]any) (*structpb.Struct, error) {
	if m == nil {
		return nil, nil
	}
	st, err := structpb.NewStruct(m)
	if err != nil {
		return nil, internal(ctx, "convert run data", err)
	}
	return st, nil
}

func (s *Server) oneAgentRun(ctx context.Context, run store.AgentRun, calls []store.ToolCall) (*trackerpb.AgentRun, error) {
	out, err := s.toAgentRuns(ctx, []store.AgentRun{run}, map[string][]store.ToolCall{run.ID: calls})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// toAgentRuns converts runs and fills in their bots, from the cache first.
func (s *Server) toAgentRuns(ctx context.Context, rows []store.AgentRun, calls map[string][]store.ToolCall) ([]*trackerpb.AgentRun, error) {
	botIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		botIDs = append(botIDs, r.BotID)
	}
	people, err := s.members.Resolve(ctx, botIDs)
	if err != nil {
		return nil, internal(ctx, "resolve agents", err)
	}
	out := make([]*trackerpb.AgentRun, 0, len(rows))
	for _, r := range rows {
		input, err := toStruct(ctx, r.Input)
		if err != nil {
			return nil, err
		}
		output, err := toStruct(ctx, r.Output)
		if err != nil {
			return nil, err
		}
		run := &trackerpb.AgentRun{
			Id: r.ID, Agent: agentKindProto(r.Agent), Bot: memberOrID(people, r.BotID), TaskId: r.TaskID, ProjectId: r.ProjectID,
			Trigger: r.Trigger, CorrelationId: r.CorrelationID, Status: runStatusProto(r.Status), Input: input, Output: output,
			Error: r.Error, StartedAt: timestamppb.New(r.StartedAt),
		}
		if !r.FinishedAt.IsZero() {
			run.FinishedAt = timestamppb.New(r.FinishedAt)
		}
		for _, c := range calls[r.ID] {
			args, err := toStruct(ctx, c.Args)
			if err != nil {
				return nil, err
			}
			result, err := toStruct(ctx, c.Result)
			if err != nil {
				return nil, err
			}
			run.ToolCalls = append(run.ToolCalls, &trackerpb.ToolCall{
				Seq: int32(c.Seq), Tool: c.Tool, Args: args, Result: result, Status: c.Status, At: timestamppb.New(c.At),
			})
		}
		out = append(out, run)
	}
	return out, nil
}

// agentKindText returns "" for an unspecified or unknown kind.
func agentKindText(k trackerpb.AgentKind) string {
	switch k {
	case trackerpb.AgentKind_AGENT_KIND_TRIAGE:
		return "triage"
	case trackerpb.AgentKind_AGENT_KIND_REVIEW:
		return "review"
	case trackerpb.AgentKind_AGENT_KIND_STANDUP:
		return "standup"
	case trackerpb.AgentKind_AGENT_KIND_NUDGE:
		return "nudge"
	}
	return ""
}

func agentKindProto(k string) trackerpb.AgentKind {
	switch k {
	case "triage":
		return trackerpb.AgentKind_AGENT_KIND_TRIAGE
	case "review":
		return trackerpb.AgentKind_AGENT_KIND_REVIEW
	case "standup":
		return trackerpb.AgentKind_AGENT_KIND_STANDUP
	case "nudge":
		return trackerpb.AgentKind_AGENT_KIND_NUDGE
	}
	return trackerpb.AgentKind_AGENT_KIND_UNSPECIFIED
}

// runStatusText returns "" for an unspecified or unknown status.
func runStatusText(st trackerpb.RunStatus) string {
	switch st {
	case trackerpb.RunStatus_RUN_STATUS_RUNNING:
		return "running"
	case trackerpb.RunStatus_RUN_STATUS_SUCCEEDED:
		return "succeeded"
	case trackerpb.RunStatus_RUN_STATUS_FAILED:
		return "failed"
	}
	return ""
}

func runStatusProto(st string) trackerpb.RunStatus {
	switch st {
	case "running":
		return trackerpb.RunStatus_RUN_STATUS_RUNNING
	case "succeeded":
		return trackerpb.RunStatus_RUN_STATUS_SUCCEEDED
	case "failed":
		return trackerpb.RunStatus_RUN_STATUS_FAILED
	}
	return trackerpb.RunStatus_RUN_STATUS_UNSPECIFIED
}
