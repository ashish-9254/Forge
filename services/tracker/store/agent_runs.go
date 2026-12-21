package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrTooManyToolCalls means a run has reached its limit of logged tool calls.
var ErrTooManyToolCalls = errors.New("too many tool calls")

// AgentRun is one run of an agent. Tracker keeps the log because the AI service has no database.
type AgentRun struct {
	ID, Agent, BotID, TaskID, ProjectID, Trigger, CorrelationID, Status, Error string
	Input, Output                                                              map[string]any // nil when none was given
	StartedAt, FinishedAt                                                      time.Time      // FinishedAt is zero while the run is running
}

// ToolCall is one tool call an agent made during a run.
type ToolCall struct {
	Seq          int
	Tool, Status string
	Args, Result map[string]any
	At           time.Time
}

func jsonOrNil(m map[string]any) (*string, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	text := string(b)
	return &text, nil
}

func decodeObject(raw *string) (map[string]any, error) {
	if raw == nil {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(*raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

const agentRunSelect = `
	select id::text, agent, bot_id::text, coalesce(task_id::text, ''), coalesce(project_id::text, ''),
	       coalesce(trigger, ''), coalesce(correlation_id, ''), status, input::text, output::text,
	       coalesce(error, ''), started_at, finished_at
	from agent_runs`

func scanAgentRun(r scanner) (AgentRun, error) {
	var a AgentRun
	var input, output *string
	var finished *time.Time
	err := r.Scan(&a.ID, &a.Agent, &a.BotID, &a.TaskID, &a.ProjectID, &a.Trigger, &a.CorrelationID, &a.Status,
		&input, &output, &a.Error, &a.StartedAt, &finished)
	if err != nil {
		return AgentRun{}, err
	}
	if a.Input, err = decodeObject(input); err != nil {
		return AgentRun{}, fmt.Errorf("read the input of run %s: %w", a.ID, err)
	}
	if a.Output, err = decodeObject(output); err != nil {
		return AgentRun{}, fmt.Errorf("read the output of run %s: %w", a.ID, err)
	}
	if finished != nil {
		a.FinishedAt = *finished
	}
	return a, nil
}

// InsertAgentRun starts a run: it is saved as running, with its start time.
func (s *Store) InsertAgentRun(ctx context.Context, r AgentRun) (AgentRun, error) {
	input, err := jsonOrNil(r.Input)
	if err != nil {
		return AgentRun{}, fmt.Errorf("encode the input of a run: %w", err)
	}
	err = s.q.QueryRow(ctx, `
		insert into agent_runs (id, agent, bot_id, task_id, project_id, trigger, correlation_id, status, input, started_at)
		values ($1::uuid, $2, $3::uuid, nullif($4::text, '')::uuid, nullif($5::text, '')::uuid,
		        nullif($6::text, ''), nullif($7::text, ''), 'running', $8::jsonb, clock_timestamp())
		returning started_at`,
		r.ID, r.Agent, r.BotID, r.TaskID, r.ProjectID, r.Trigger, r.CorrelationID, input).Scan(&r.StartedAt)
	if err != nil {
		return AgentRun{}, fmt.Errorf("start a %s run: %w", r.Agent, err)
	}
	r.Status = "running"
	return r, nil
}

func (s *Store) FindAgentRun(ctx context.Context, id string) (AgentRun, error) {
	return s.findAgentRun(ctx, id, "")
}

// FindAgentRunForUpdate finds a run and locks its row until the transaction ends, so that
// the calls that add to a run take turns.
func (s *Store) FindAgentRunForUpdate(ctx context.Context, id string) (AgentRun, error) {
	return s.findAgentRun(ctx, id, " for update")
}

func (s *Store) findAgentRun(ctx context.Context, id, lock string) (AgentRun, error) {
	a, err := scanAgentRun(s.q.QueryRow(ctx, agentRunSelect+` where id = $1::uuid`+lock, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("find agent run %s: %w", id, err)
	}
	return a, nil
}

// AddToolCall logs a tool call under the next sequence number and returns that number. It
// returns ErrTooManyToolCalls when the run already has max calls. Call it with the run locked.
func (s *Store) AddToolCall(ctx context.Context, runID string, c ToolCall, max int) (int, error) {
	args, err := jsonOrNil(c.Args)
	if err != nil {
		return 0, fmt.Errorf("encode tool call arguments: %w", err)
	}
	result, err := jsonOrNil(c.Result)
	if err != nil {
		return 0, fmt.Errorf("encode a tool call result: %w", err)
	}
	var seq int
	err = s.q.QueryRow(ctx, `
		insert into agent_tool_calls (id, run_id, seq, tool, args, result, status, at)
		select gen_random_uuid(), $1::uuid, coalesce(max(seq), 0) + 1, $2::text, $3::jsonb, $4::jsonb, $5::text, clock_timestamp()
		from agent_tool_calls where run_id = $1::uuid
		having count(*) < $6::int
		returning seq`, runID, c.Tool, args, result, c.Status, max).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrTooManyToolCalls
	}
	if err != nil {
		return 0, fmt.Errorf("log a tool call of run %s: %w", runID, err)
	}
	return seq, nil
}

// ToolCallsOf returns a run's tool calls in the order they were made.
func (s *Store) ToolCallsOf(ctx context.Context, runID string) ([]ToolCall, error) {
	rows, err := s.q.Query(ctx, `
		select seq, tool, coalesce(status, ''), args::text, result::text, at
		from agent_tool_calls where run_id = $1::uuid order by seq`, runID)
	if err != nil {
		return nil, fmt.Errorf("read the tool calls of run %s: %w", runID, err)
	}
	defer rows.Close()
	var out []ToolCall
	for rows.Next() {
		var c ToolCall
		var args, result *string
		if err := rows.Scan(&c.Seq, &c.Tool, &c.Status, &args, &result, &c.At); err != nil {
			return nil, fmt.Errorf("read tool call: %w", err)
		}
		if c.Args, err = decodeObject(args); err != nil {
			return nil, fmt.Errorf("read tool call arguments: %w", err)
		}
		if c.Result, err = decodeObject(result); err != nil {
			return nil, fmt.Errorf("read a tool call result: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FinishAgentRun marks a running run as succeeded or failed. A run that is not running is not found.
func (s *Store) FinishAgentRun(ctx context.Context, id, status string, output map[string]any, errText string) error {
	out, err := jsonOrNil(output)
	if err != nil {
		return fmt.Errorf("encode the output of a run: %w", err)
	}
	tag, err := s.q.Exec(ctx, `
		update agent_runs
		set status = $2, output = $3::jsonb, error = nullif($4::text, ''), finished_at = clock_timestamp()
		where id = $1::uuid and status = 'running'`, id, status, out, errText)
	if err != nil {
		return fmt.Errorf("finish run %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AgentRunFilter says which runs to list. Without AllProjects only runs of ProjectIDs are listed.
type AgentRunFilter struct {
	AllProjects bool
	ProjectIDs  []string
	TaskID      string          // optional
	Agent       string          // optional
	Before      *TimelineCursor // where the previous (newer) page ended; nil starts from the newest
	Limit       int
}

// ListAgentRuns returns runs, newest first.
func (s *Store) ListAgentRuns(ctx context.Context, f AgentRunFilter) ([]AgentRun, error) {
	var before *time.Time
	beforeID := ""
	if f.Before != nil {
		before, beforeID = &f.Before.At, f.Before.ID
	}
	rows, err := s.q.Query(ctx, agentRunSelect+`
		where ($1::bool or project_id = any($2::uuid[]))
		  and ($3::text = '' or agent = $3::text)
		  and ($4::text = '' or task_id = nullif($4::text, '')::uuid)
		  and ($5::timestamptz is null or (started_at, id) < ($5::timestamptz, nullif($6::text, '')::uuid))
		order by started_at desc, id desc
		limit $7`, f.AllProjects, f.ProjectIDs, f.Agent, f.TaskID, before, beforeID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list agent runs: %w", err)
	}
	defer rows.Close()
	var out []AgentRun
	for rows.Next() {
		a, err := scanAgentRun(rows)
		if err != nil {
			return nil, fmt.Errorf("read agent run: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MentorProjectIDs returns the projects a member is a Mentor on.
func (s *Store) MentorProjectIDs(ctx context.Context, memberID string) ([]string, error) {
	rows, err := s.q.Query(ctx, `
		select project_id::text from project_members
		where member_id = $1::uuid and role = 'mentor' order by project_id`, memberID)
	if err != nil {
		return nil, fmt.Errorf("list the projects %s mentors: %w", memberID, err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read project id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
