package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
)

// TimelineEntry is one line of a task's activity log. The log is append-only.
type TimelineEntry struct {
	TaskID     string
	ActorID    string // empty for entries that come from GitHub
	Type       string // created, state_changed, handoff, ci_result, ...
	Data       map[string]any
	LinkURL    string
	Visibility string // public or internal; empty means public
	CommentID  string
}

// AddTimelineEntry appends an entry. Write it in the same transaction as the change it records.
func (s *Store) AddTimelineEntry(ctx context.Context, e TimelineEntry) error {
	data := e.Data
	if data == nil {
		data = map[string]any{}
	}
	payload, err := json.Marshal(markVia(ctx, data))
	if err != nil {
		return fmt.Errorf("serialize timeline entry %q: %w", e.Type, err)
	}
	visibility := e.Visibility
	if visibility == "" {
		visibility = "public"
	}
	// clock_timestamp() keeps entries from one transaction in the order they were written.
	_, err = s.q.Exec(ctx, `
		insert into timeline_events (id, task_id, actor_id, type, data, link_url, visibility, comment_id, created_at)
		values ($1::uuid, $2::uuid, nullif($3::text, '')::uuid, $4, $5::jsonb, nullif($6::text, ''), $7,
		        nullif($8::text, '')::uuid, clock_timestamp())`,
		uuid.NewString(), e.TaskID, e.ActorID, e.Type, string(payload), e.LinkURL, visibility, e.CommentID)
	if err != nil {
		return fmt.Errorf("add %q to the timeline of task %s: %w", e.Type, e.TaskID, err)
	}
	return nil
}
