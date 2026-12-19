package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// TimelineRow is one timeline entry as it is read back, with its task's key.
type TimelineRow struct {
	ID, TaskID, TaskKey, ActorID, Type, LinkURL, Visibility, CommentID string
	Data                                                               map[string]any
	CreatedAt                                                          time.Time
}

// TimelineCursor marks where the previous page ended: the time and id of its last entry.
type TimelineCursor struct {
	At time.Time
	ID string
}

// TimelineFilter says which entries of one task to read.
type TimelineFilter struct {
	TaskID   string
	Internal bool            // true includes internal entries; false shows public ones only
	After    *TimelineCursor // nil starts from the oldest
	Limit    int
}

// timelineSelect reads timeline entries together with the key of their task.
const timelineSelect = `
	select e.id::text, e.task_id::text, p.key || '-' || t.number::text, coalesce(e.actor_id::text, ''),
	       e.type, e.data::text, coalesce(e.link_url, ''), e.visibility, coalesce(e.comment_id::text, ''), e.created_at
	from timeline_events e
	join tasks t on t.id = e.task_id
	join projects p on p.id = t.project_id`

// ListTimeline returns a task's entries, oldest first.
func (s *Store) ListTimeline(ctx context.Context, f TimelineFilter) ([]TimelineRow, error) {
	var at *time.Time
	afterID := ""
	if f.After != nil {
		at, afterID = &f.After.At, f.After.ID
	}
	rows, err := s.q.Query(ctx, timelineSelect+`
		where e.task_id = $1::uuid
		  and ($2::bool or e.visibility = 'public')
		  and ($3::timestamptz is null or (e.created_at, e.id) > ($3::timestamptz, nullif($4::text, '')::uuid))
		order by e.created_at, e.id
		limit $5`, f.TaskID, f.Internal, at, afterID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("read the timeline of task %s: %w", f.TaskID, err)
	}
	return readTimelineRows(rows)
}

// readTimelineRows reads and closes the rows of a query that selected timelineSelect.
func readTimelineRows(rows pgx.Rows) ([]TimelineRow, error) {
	defer rows.Close()
	var out []TimelineRow
	for rows.Next() {
		var r TimelineRow
		var data string
		if err := rows.Scan(&r.ID, &r.TaskID, &r.TaskKey, &r.ActorID, &r.Type, &data, &r.LinkURL,
			&r.Visibility, &r.CommentID, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("read timeline entry: %w", err)
		}
		if err := json.Unmarshal([]byte(data), &r.Data); err != nil {
			return nil, fmt.Errorf("read the data of timeline entry %s: %w", r.ID, err)
		}
		if r.Data == nil {
			r.Data = map[string]any{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
