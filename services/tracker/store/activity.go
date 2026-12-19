package store

import (
	"context"
	"fmt"
	"time"
)

// ActivityFilter says which entries of a project's activity feed to read.
type ActivityFilter struct {
	ProjectID string
	Internal  bool            // true includes internal entries; false shows public ones only
	Since     *time.Time      // only entries at or after this time; nil means all
	Before    *TimelineCursor // where the previous (newer) page ended; nil starts from the newest
	Limit     int
}

// ListProjectActivity returns the timeline entries of every task in a project, newest first.
func (s *Store) ListProjectActivity(ctx context.Context, f ActivityFilter) ([]TimelineRow, error) {
	var before *time.Time
	beforeID := ""
	if f.Before != nil {
		before, beforeID = &f.Before.At, f.Before.ID
	}
	rows, err := s.q.Query(ctx, timelineSelect+`
		where t.project_id = $1::uuid
		  and ($2::bool or e.visibility = 'public')
		  and ($3::timestamptz is null or e.created_at >= $3::timestamptz)
		  and ($4::timestamptz is null or (e.created_at, e.id) < ($4::timestamptz, nullif($5::text, '')::uuid))
		order by e.created_at desc, e.id desc
		limit $6`, f.ProjectID, f.Internal, f.Since, before, beforeID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("read the activity of project %s: %w", f.ProjectID, err)
	}
	return readTimelineRows(rows)
}
