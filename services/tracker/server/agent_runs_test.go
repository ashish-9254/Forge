package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"

	"tracker/auth"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
)

const (
	kindTriage  = trackerpb.AgentKind_AGENT_KIND_TRIAGE
	kindReview  = trackerpb.AgentKind_AGENT_KIND_REVIEW
	kindStandup = trackerpb.AgentKind_AGENT_KIND_STANDUP
	kindNudge   = trackerpb.AgentKind_AGENT_KIND_NUDGE
)

// agentCtx is a bot calling with a token that carries the agents:log scope.
func agentCtx(bot *identitypb.Member) context.Context {
	return callerCtx(idOf(bot), []string{"agents:log"})
}

func obj(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	st, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func startRun(sc scene, ctx context.Context, agent trackerpb.AgentKind, task, project, trigger string, input *structpb.Struct) (*trackerpb.AgentRun, error) {
	return sc.srv.StartAgentRun(ctx, &trackerpb.StartAgentRunRequest{Agent: agent, Task: task, Project: project, Trigger: trigger, Input: input})
}

func mustStart(t *testing.T, sc scene, ctx context.Context, agent trackerpb.AgentKind, task, project string) *trackerpb.AgentRun {
	t.Helper()
	run, err := startRun(sc, ctx, agent, task, project, "evt", nil)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	return run
}

func listRuns(sc scene, ctx context.Context, req *trackerpb.ListAgentRunsRequest) (*trackerpb.ListAgentRunsResponse, error) {
	return sc.srv.ListAgentRuns(ctx, req)
}

func runIDs(resp *trackerpb.ListAgentRunsResponse) []string {
	var out []string
	for _, r := range resp.GetRuns() {
		out = append(out, r.GetId())
	}
	return out
}

func TestAnAgentLogsARunFromStartToFinish(t *testing.T) {
	bot := botOf("Triage bot")
	sc := newScene(t, bot)
	task := newTask(t, sc, nil)
	ctx := agentCtx(bot)

	run, err := startRun(sc, ctx, kindTriage, keyOf(task), "", "evt-1", obj(t, map[string]any{"task": keyOf(task)}))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if run.GetId() == "" || run.GetAgent() != kindTriage || run.GetBot().GetDisplayName() != "Triage bot" || run.GetTaskId() != taskID(task) ||
		run.GetProjectId() == "" || run.GetTrigger() != "evt-1" || run.GetCorrelationId() != auth.CorrelationID(ctx) ||
		run.GetStatus() != trackerpb.RunStatus_RUN_STATUS_RUNNING || run.GetStartedAt() == nil || run.GetFinishedAt() != nil ||
		run.GetInput().AsMap()["task"] != keyOf(task) {
		t.Fatalf("unexpected run %v", run)
	}

	calls := []struct{ tool, status string }{{"get_task", ""}, {"add_comment", "error"}}
	for i, c := range calls {
		_, err := sc.srv.RecordToolCall(ctx, &trackerpb.RecordToolCallRequest{
			RunId: run.GetId(), Tool: c.tool, Status: c.status,
			Args: obj(t, map[string]any{"i": i}), Result: obj(t, map[string]any{"ok": true}),
		})
		if err != nil {
			t.Fatalf("tool call %d: %v", i, err)
		}
	}
	finished, err := sc.srv.FinishAgentRun(ctx, &trackerpb.FinishAgentRunRequest{
		RunId: run.GetId(), Status: trackerpb.RunStatus_RUN_STATUS_SUCCEEDED, Output: obj(t, map[string]any{"label": "bug"}),
	})
	if err != nil || finished.GetStatus() != trackerpb.RunStatus_RUN_STATUS_SUCCEEDED || finished.GetFinishedAt() == nil || finished.GetOutput().AsMap()["label"] != "bug" {
		t.Fatalf("unexpected finished run %v, %v", finished, err)
	}

	got, err := sc.srv.GetAgentRun(mentorOf(sc.riya), &trackerpb.GetAgentRunRequest{Id: run.GetId()})
	if err != nil || len(got.GetToolCalls()) != 2 {
		t.Fatalf("expected 2 tool calls, got %v, %v", got, err)
	}
	first, second := got.GetToolCalls()[0], got.GetToolCalls()[1]
	if first.GetSeq() != 1 || first.GetTool() != "get_task" || first.GetStatus() != "ok" || first.GetArgs().AsMap()["i"] != float64(0) ||
		first.GetResult().AsMap()["ok"] != true || first.GetAt() == nil || second.GetSeq() != 2 || second.GetStatus() != "error" {
		t.Fatalf("unexpected tool calls %v and %v", first, second)
	}
	listed, err := listRuns(sc, mentorOf(sc.riya), &trackerpb.ListAgentRunsRequest{})
	if err != nil || !slices.Equal(runIDs(listed), []string{run.GetId()}) || len(listed.GetRuns()[0].GetToolCalls()) != 0 {
		t.Fatalf("expected the run in the list, without its tool calls, got %v, %v", runIDs(listed), err)
	}
}

func TestOnlyAnAgentWithTheLogScopeWritesRunLogs(t *testing.T) {
	bot := botOf("Triage bot")
	sc := newScene(t, bot)
	task := newTask(t, sc, nil)
	someRun := uuid.NewString()

	refused := map[string]context.Context{
		"a mentor with the scope":         callerCtx(idOf(sc.riya), []string{"agents:log"}, "mentor"),
		"an admin":                        adminCtx(sc.admin),
		"an agent with another scope":     callerCtx(idOf(bot), []string{"tasks:read"}),
		"an agent with an unscoped login": callerCtx(idOf(bot), nil),
	}
	for name, ctx := range refused {
		_, startErr := startRun(sc, ctx, kindTriage, keyOf(task), "", "evt", nil)
		_, callErr := sc.srv.RecordToolCall(ctx, &trackerpb.RecordToolCallRequest{RunId: someRun, Tool: "t"})
		_, endErr := sc.srv.FinishAgentRun(ctx, &trackerpb.FinishAgentRunRequest{RunId: someRun, Status: trackerpb.RunStatus_RUN_STATUS_FAILED})
		for call, err := range map[string]error{"start": startErr, "record": callErr, "finish": endErr} {
			wantNamed(t, name+", "+call, err, codes.PermissionDenied)
		}
	}
	_, err := startRun(sc, context.Background(), kindTriage, keyOf(task), "", "evt", nil)
	wantCode(t, err, codes.Unauthenticated)
	if n := countRows(t, sc, `select count(*) from agent_runs where bot_id = $1::uuid`, idOf(bot)); n != 0 {
		t.Fatalf("refused calls must leave no run behind, found %d", n)
	}
}

func TestARunBelongsToItsAgentAndStopsWhenFinished(t *testing.T) {
	first, second := botOf("Triage bot"), botOf("Review bot")
	sc := newScene(t, first, second)
	task := newTask(t, sc, nil)
	run := mustStart(t, sc, agentCtx(first), kindTriage, keyOf(task), "")
	call := func(ctx context.Context, tool, outcome string) error {
		_, err := sc.srv.RecordToolCall(ctx, &trackerpb.RecordToolCallRequest{RunId: run.GetId(), Tool: tool, Status: outcome})
		return err
	}
	finish := func(ctx context.Context, st trackerpb.RunStatus, errText string) error {
		_, err := sc.srv.FinishAgentRun(ctx, &trackerpb.FinishAgentRunRequest{RunId: run.GetId(), Status: st, Error: errText})
		return err
	}
	failedStatus := trackerpb.RunStatus_RUN_STATUS_FAILED
	succeeded := trackerpb.RunStatus_RUN_STATUS_SUCCEEDED

	wantNamed(t, "another agent records", call(agentCtx(second), "t", ""), codes.PermissionDenied)
	wantNamed(t, "another agent finishes", finish(agentCtx(second), failedStatus, ""), codes.PermissionDenied)
	wantNamed(t, "an empty tool", call(agentCtx(first), " ", ""), codes.InvalidArgument)
	wantNamed(t, "a bad tool status", call(agentCtx(first), "t", "maybe"), codes.InvalidArgument)
	wantNamed(t, "a long tool name", call(agentCtx(first), strings.Repeat("t", 101), ""), codes.InvalidArgument)
	wantNamed(t, "finishing as running", finish(agentCtx(first), trackerpb.RunStatus_RUN_STATUS_RUNNING, ""), codes.InvalidArgument)
	wantNamed(t, "finishing with no status", finish(agentCtx(first), trackerpb.RunStatus_RUN_STATUS_UNSPECIFIED, ""), codes.InvalidArgument)
	wantNamed(t, "an error on a success", finish(agentCtx(first), succeeded, "boom"), codes.InvalidArgument)
	wantNamed(t, "a long error", finish(agentCtx(first), failedStatus, strings.Repeat("e", 2001)), codes.InvalidArgument)
	_, err := sc.srv.RecordToolCall(agentCtx(first), &trackerpb.RecordToolCallRequest{RunId: uuid.NewString(), Tool: "t"})
	wantNamed(t, "an unknown run", err, codes.NotFound)
	_, err = sc.srv.RecordToolCall(agentCtx(first), &trackerpb.RecordToolCallRequest{RunId: "nope", Tool: "t"})
	wantNamed(t, "a malformed run id", err, codes.InvalidArgument)
	if n := countRows(t, sc, `select count(*) from agent_tool_calls where run_id = $1::uuid`, run.GetId()); n != 0 {
		t.Fatalf("refused calls must log nothing, found %d", n)
	}

	execSQL(t, sc, `insert into agent_tool_calls (id, run_id, seq, tool) select gen_random_uuid(), $1::uuid, g, 't' from generate_series(1, 500) g`, run.GetId())
	wantNamed(t, "the 501st tool call", call(agentCtx(first), "t", ""), codes.FailedPrecondition)
	execSQL(t, sc, `delete from agent_tool_calls where run_id = $1::uuid and seq > 1`, run.GetId())

	if err := finish(agentCtx(first), failedStatus, "the model said no"); err != nil {
		t.Fatalf("finish: %v", err)
	}
	got, err := sc.srv.GetAgentRun(mentorOf(sc.riya), &trackerpb.GetAgentRunRequest{Id: run.GetId()})
	if err != nil || got.GetStatus() != trackerpb.RunStatus_RUN_STATUS_FAILED || got.GetError() != "the model said no" {
		t.Fatalf("expected a failed run with its error, got %v, %v", got, err)
	}
	wantNamed(t, "a tool call after the end", call(agentCtx(first), "t", ""), codes.FailedPrecondition)
	wantNamed(t, "finishing twice", finish(agentCtx(first), succeeded, ""), codes.FailedPrecondition)
}

func TestStartingARunNeedsAKindAScopeAndAnActiveProject(t *testing.T) {
	bot := botOf("Standup bot")
	sc := newScene(t, bot)
	task := newTask(t, sc, nil)
	ctx := agentCtx(bot)
	start := func(agent trackerpb.AgentKind, taskRef, projectRef, trigger string, input *structpb.Struct) error {
		_, err := startRun(sc, ctx, agent, taskRef, projectRef, trigger, input)
		return err
	}

	wantNamed(t, "no kind", start(trackerpb.AgentKind_AGENT_KIND_UNSPECIFIED, keyOf(task), "", "", nil), codes.InvalidArgument)
	wantNamed(t, "neither task nor project", start(kindStandup, "", "", "", nil), codes.InvalidArgument)
	wantNamed(t, "an unknown task", start(kindStandup, sc.key+"-99", "", "", nil), codes.NotFound)
	wantNamed(t, "an unknown project", start(kindStandup, "", "ZZZNOPE", "", nil), codes.NotFound)
	wantNamed(t, "a long trigger", start(kindStandup, "", sc.key, strings.Repeat("x", 201), nil), codes.InvalidArgument)
	wantNamed(t, "a huge input", start(kindStandup, "", sc.key, "", obj(t, map[string]any{"text": strings.Repeat("a", 300*1024)})), codes.InvalidArgument)

	byProject, err := startRun(sc, ctx, kindStandup, "", sc.key, "08:00", nil)
	if err != nil || byProject.GetTaskId() != "" || byProject.GetProjectId() == "" {
		t.Fatalf("a standup run has a project and no task, got %v, %v", byProject, err)
	}
	both, err := startRun(sc, ctx, kindTriage, keyOf(task), sc.key, "", nil)
	if err != nil || both.GetTaskId() != taskID(task) || both.GetProjectId() != byProject.GetProjectId() {
		t.Fatalf("a task and its own project agree, got %v, %v", both, err)
	}

	started := mustStart(t, sc, ctx, kindNudge, "", sc.key)
	archiveProject(t, sc)
	wantNamed(t, "an archived project", start(kindStandup, "", sc.key, "", nil), codes.FailedPrecondition)
	// A run that began before the archive can still be logged and closed, so it is never stuck.
	if _, err := sc.srv.RecordToolCall(ctx, &trackerpb.RecordToolCallRequest{RunId: started.GetId(), Tool: "t"}); err != nil {
		t.Fatalf("record after archive: %v", err)
	}
	if _, err := sc.srv.FinishAgentRun(ctx, &trackerpb.FinishAgentRunRequest{RunId: started.GetId(), Status: trackerpb.RunStatus_RUN_STATUS_SUCCEEDED}); err != nil {
		t.Fatalf("finish after archive: %v", err)
	}
}

func TestRunTracesAreForMentorsAndAdminsOfTheProject(t *testing.T) {
	bot := botOf("Triage bot")
	sc := newScene(t, bot)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	task := newTask(t, sc, nil)
	run := mustStart(t, sc, agentCtx(bot), kindTriage, keyOf(task), "")
	get := func(ctx context.Context) error {
		_, err := sc.srv.GetAgentRun(ctx, &trackerpb.GetAgentRunRequest{Id: run.GetId()})
		return err
	}

	for name, ctx := range map[string]context.Context{"the project mentor": mentorOf(sc.riya), "an admin": adminCtx(sc.admin)} {
		if err := get(ctx); err != nil {
			t.Errorf("%s may read a trace: %v", name, err)
		}
		resp, err := listRuns(sc, ctx, &trackerpb.ListAgentRunsRequest{})
		if err != nil || !slices.Contains(runIDs(resp), run.GetId()) {
			t.Errorf("%s sees the run in the list, got %v, %v", name, runIDs(resp), err)
		}
	}

	missing := func() error {
		_, err := sc.srv.GetAgentRun(adminCtx(sc.admin), &trackerpb.GetAgentRunRequest{Id: uuid.NewString()})
		return err
	}()
	for name, ctx := range map[string]context.Context{"a developer": developerOf(sc.aman), "a stranger": mentorOf(sc.sana), "the agent itself": callerCtx(idOf(bot), []string{"tasks:read"})} {
		err := get(ctx)
		wantNamed(t, name+" reading a trace", err, codes.NotFound)
		if err != nil && err.Error() != missing.Error() {
			t.Errorf("%s: a hidden run must look exactly like a missing one", name)
		}
		resp, err := listRuns(sc, ctx, &trackerpb.ListAgentRunsRequest{})
		if err != nil || len(resp.GetRuns()) != 0 {
			t.Errorf("%s sees an empty list, got %v, %v", name, runIDs(resp), err)
		}
	}
	_, err := listRuns(sc, developerOf(sc.aman), &trackerpb.ListAgentRunsRequest{Project: sc.key})
	wantNamed(t, "a developer naming the project", err, codes.NotFound)
	_, err = listRuns(sc, developerOf(sc.aman), &trackerpb.ListAgentRunsRequest{Task: keyOf(task)})
	wantNamed(t, "a developer naming the task", err, codes.NotFound)
	_, err = listRuns(sc, mentorOf(sc.sana), &trackerpb.ListAgentRunsRequest{Project: sc.key})
	wantNamed(t, "a stranger naming the project", err, codes.NotFound)
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	wantNamed(t, "a write-only token", get(writeOnly), codes.PermissionDenied)
	_, err = listRuns(sc, writeOnly, &trackerpb.ListAgentRunsRequest{})
	wantNamed(t, "a write-only token listing", err, codes.PermissionDenied)
}

func TestListAgentRunsFiltersAndPages(t *testing.T) {
	bot := botOf("Agent")
	sc := newScene(t, bot)
	taskA := newTask(t, sc, nil)
	taskB := newTask(t, sc, nil)
	ctx := agentCtx(bot)
	triage := mustStart(t, sc, ctx, kindTriage, keyOf(taskA), "").GetId()
	review := mustStart(t, sc, ctx, kindReview, keyOf(taskA), "").GetId()
	standup := mustStart(t, sc, ctx, kindStandup, "", sc.key).GetId()
	nudge := mustStart(t, sc, ctx, kindNudge, keyOf(taskB), "").GetId()
	asRiya := mentorOf(sc.riya)
	list := func(req *trackerpb.ListAgentRunsRequest) []string {
		t.Helper()
		resp, err := listRuns(sc, asRiya, req)
		if err != nil {
			t.Fatalf("list %v: %v", req, err)
		}
		return runIDs(resp)
	}

	if got := list(&trackerpb.ListAgentRunsRequest{}); !slices.Equal(got, []string{nudge, standup, review, triage}) {
		t.Fatalf("expected every run, newest first, got %v", got)
	}
	if got := list(&trackerpb.ListAgentRunsRequest{Agent: kindReview}); !slices.Equal(got, []string{review}) {
		t.Fatalf("expected only the review run, got %v", got)
	}
	if got := list(&trackerpb.ListAgentRunsRequest{Task: keyOf(taskA)}); !slices.Equal(got, []string{review, triage}) {
		t.Fatalf("expected the runs of the first task, got %v", got)
	}
	if got := list(&trackerpb.ListAgentRunsRequest{Task: keyOf(taskA), Agent: kindTriage}); !slices.Equal(got, []string{triage}) {
		t.Fatalf("expected the triage run of the first task, got %v", got)
	}
	if got := list(&trackerpb.ListAgentRunsRequest{Project: sc.key}); len(got) != 4 {
		t.Fatalf("expected all 4 runs of the project, got %v", got)
	}
	if got := runIDs(mustList(t, sc, adminCtx(sc.admin), &trackerpb.ListAgentRunsRequest{})); !slices.Contains(got, triage) || !slices.Contains(got, review) || !slices.Contains(got, standup) || !slices.Contains(got, nudge) {
		t.Fatalf("an admin sees every run, got %v", got)
	}

	var paged []string
	token := ""
	for pages := 0; pages < 10; pages++ {
		resp, err := listRuns(sc, asRiya, &trackerpb.ListAgentRunsRequest{PageSize: 3, PageToken: token})
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		paged = append(paged, runIDs(resp)...)
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	if !slices.Equal(paged, []string{nudge, standup, review, triage}) {
		t.Fatalf("expected every run once, newest first, across the pages, got %v", paged)
	}

	_, err := listRuns(sc, asRiya, &trackerpb.ListAgentRunsRequest{PageToken: "not-a-token"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = listRuns(sc, asRiya, &trackerpb.ListAgentRunsRequest{PageSize: -1})
	wantCode(t, err, codes.InvalidArgument)
	_, err = listRuns(sc, asRiya, &trackerpb.ListAgentRunsRequest{Task: "not a key"})
	wantCode(t, err, codes.InvalidArgument)
}

func mustList(t *testing.T, sc scene, ctx context.Context, req *trackerpb.ListAgentRunsRequest) *trackerpb.ListAgentRunsResponse {
	t.Helper()
	resp, err := listRuns(sc, ctx, req)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return resp
}
