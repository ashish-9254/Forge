package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestAnAgentRunIsLoggedAndFinished(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Triaged")
	bot := uuid.NewString()

	run, err := s.InsertAgentRun(ctx, AgentRun{
		ID: uuid.NewString(), Agent: "triage", BotID: bot, TaskID: task.ID, ProjectID: p.ID, Trigger: "evt-1",
		CorrelationID: "corr-1", Input: map[string]any{"task": "CHK-1"},
	})
	if err != nil || run.Status != "running" || run.StartedAt.IsZero() {
		t.Fatalf("unexpected run %+v, %v", run, err)
	}
	got, err := s.FindAgentRun(ctx, run.ID)
	if err != nil || got.Agent != "triage" || got.BotID != bot || got.TaskID != task.ID || got.ProjectID != p.ID ||
		got.Trigger != "evt-1" || got.CorrelationID != "corr-1" || got.Input["task"] != "CHK-1" || got.Output != nil || !got.FinishedAt.IsZero() {
		t.Fatalf("unexpected run %+v, %v", got, err)
	}
	if _, err := s.FindAgentRunForUpdate(ctx, run.ID); err != nil {
		t.Fatalf("lock the run: %v", err)
	}

	first, err := s.AddToolCall(ctx, run.ID, ToolCall{Tool: "get_task", Status: "ok", Args: map[string]any{"task": "CHK-1"}, Result: map[string]any{"found": true}}, 2)
	second, err2 := s.AddToolCall(ctx, run.ID, ToolCall{Tool: "add_comment", Status: "error"}, 2)
	if err != nil || err2 != nil || first != 1 || second != 2 {
		t.Fatalf("expected sequence numbers 1 and 2, got %d, %d, %v, %v", first, second, err, err2)
	}
	if _, err := s.AddToolCall(ctx, run.ID, ToolCall{Tool: "third", Status: "ok"}, 2); !errors.Is(err, ErrTooManyToolCalls) {
		t.Fatalf("expected ErrTooManyToolCalls, got %v", err)
	}
	calls, err := s.ToolCallsOf(ctx, run.ID)
	if err != nil || len(calls) != 2 || calls[0].Seq != 1 || calls[0].Tool != "get_task" || calls[0].Args["task"] != "CHK-1" ||
		calls[0].Result["found"] != true || calls[1].Seq != 2 || calls[1].Status != "error" || calls[1].Args != nil || calls[0].At.IsZero() {
		t.Fatalf("unexpected tool calls %+v, %v", calls, err)
	}

	if err := s.FinishAgentRun(ctx, run.ID, "succeeded", map[string]any{"label": "bug"}, ""); err != nil {
		t.Fatal(err)
	}
	done, err := s.FindAgentRun(ctx, run.ID)
	if err != nil || done.Status != "succeeded" || done.Output["label"] != "bug" || done.Error != "" || done.FinishedAt.IsZero() {
		t.Fatalf("unexpected finished run %+v, %v", done, err)
	}
	if err := s.FinishAgentRun(ctx, run.ID, "failed", nil, "again"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a finished run cannot finish again, got %v", err)
	}
	if _, err := s.FindAgentRun(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestListAgentRunsFiltersAndPages(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p := mustInsert(t, s, newProject(newKey()))
	other := mustInsert(t, s, newProject(newKey()))
	task := mustTask(t, s, p.ID, "Has runs")
	mentor := uuid.NewString()
	if err := s.AddProjectMember(ctx, p.ID, mentor, "mentor"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProjectMember(ctx, other.ID, mentor, "developer"); err != nil {
		t.Fatal(err)
	}
	start := func(agent, taskID, projectID string) string {
		t.Helper()
		run, err := s.InsertAgentRun(ctx, AgentRun{ID: uuid.NewString(), Agent: agent, BotID: uuid.NewString(), TaskID: taskID, ProjectID: projectID})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	a := start("triage", task.ID, p.ID)
	b := start("review", task.ID, p.ID)
	c := start("standup", "", p.ID)
	d := start("nudge", "", other.ID)
	ids := func(runs []AgentRun) []string {
		var out []string
		for _, r := range runs {
			out = append(out, r.ID)
		}
		return out
	}

	mine, err := s.MentorProjectIDs(ctx, mentor)
	if err != nil || !slices.Equal(mine, []string{p.ID}) {
		t.Fatalf("expected only the project they mentor, got %v, %v", mine, err)
	}
	all, err := s.ListAgentRuns(ctx, AgentRunFilter{AllProjects: true, Limit: 10})
	if err != nil || !slices.Equal(ids(all)[:4], []string{d, c, b, a}) {
		t.Fatalf("expected the four runs newest first, got %v, %v", ids(all), err)
	}
	visible, err := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: mine, Limit: 10})
	if err != nil || !slices.Equal(ids(visible), []string{c, b, a}) {
		t.Fatalf("expected only the mentored project's runs, got %v, %v", ids(visible), err)
	}
	if none, err := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: nil, Limit: 10}); err != nil || len(none) != 0 {
		t.Fatalf("a caller who mentors nothing sees nothing, got %v, %v", ids(none), err)
	}
	byAgent, err := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: mine, Agent: "review", Limit: 10})
	byTask, err2 := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: mine, TaskID: task.ID, Limit: 10})
	if err != nil || err2 != nil || !slices.Equal(ids(byAgent), []string{b}) || !slices.Equal(ids(byTask), []string{b, a}) {
		t.Fatalf("unexpected filters: %v and %v, %v, %v", ids(byAgent), ids(byTask), err, err2)
	}

	first, err := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: mine, Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("expected a page of 2, got %v, %v", ids(first), err)
	}
	cursor := &TimelineCursor{At: first[1].StartedAt, ID: first[1].ID}
	rest, err := s.ListAgentRuns(ctx, AgentRunFilter{ProjectIDs: mine, Before: cursor, Limit: 10})
	if err != nil || !slices.Equal(ids(rest), []string{a}) {
		t.Fatalf("expected the older run after the cursor, got %v, %v", ids(rest), err)
	}
}
