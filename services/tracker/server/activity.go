package server

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// ListProjectActivity returns the timeline entries of every task in a project, newest first.
// since is inclusive. Internal entries are shown only to Mentors on the project and Admins.
// Archived projects can still be read.
func (s *Server) ListProjectActivity(ctx context.Context, req *trackerpb.ListProjectActivityRequest) (*trackerpb.ListProjectActivityResponse, error) {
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
	var since *time.Time
	if ts := req.GetSince(); ts != nil {
		if err := ts.CheckValid(); err != nil {
			return nil, status.Error(codes.InvalidArgument, "since is not a valid time")
		}
		at := ts.AsTime()
		since = &at
	}
	project, err := s.readableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}
	seeInternal, err := s.mayReadInternal(ctx, caller, project.ID)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Store().ListProjectActivity(ctx, store.ActivityFilter{
		ProjectID: project.ID, Internal: seeInternal, Since: since, Before: before, Limit: limit + 1, // one more, to know whether a next page exists
	})
	if err != nil {
		return nil, internal(ctx, "list project activity", err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeTimelineCursor(rows[len(rows)-1]) // the same (time, id) cursor, read as "older than this"
	}
	out, err := s.toTimelineEvents(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListProjectActivityResponse{Events: out, NextPageToken: next}, nil
}
