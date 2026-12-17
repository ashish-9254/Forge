package server

import (
	"context"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

const (
	defaultSearchLimit = 25
	maxSearchLimit     = 100
	maxSearchWords     = 5
	maxSearchLength    = 100
)

// SearchTasks finds tasks whose title, description or key contains every word of the query.
// It covers the projects the caller belongs to (all of them for an admin), or one project.
func (s *Server) SearchTasks(ctx context.Context, req *trackerpb.SearchTasksRequest) (*trackerpb.SearchTasksResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(req.GetQuery())
	words := strings.Fields(query)
	switch {
	case len(words) == 0:
		return nil, status.Error(codes.InvalidArgument, "query is required")
	case utf8.RuneCountInString(query) > maxSearchLength:
		return nil, status.Errorf(codes.InvalidArgument, "the query can be at most %d characters", maxSearchLength)
	case len(words) > maxSearchWords:
		return nil, status.Errorf(codes.InvalidArgument, "use at most %d words", maxSearchWords)
	}
	limit := int(req.GetLimit())
	switch {
	case limit < 0:
		return nil, status.Error(codes.InvalidArgument, "limit cannot be negative")
	case limit == 0:
		limit = defaultSearchLimit
	case limit > maxSearchLimit:
		limit = maxSearchLimit
	}

	search := store.TaskSearch{MemberID: caller.MemberID, All: caller.IsAdmin(), Words: words, Exact: query, Limit: limit}
	if strings.TrimSpace(req.GetProject()) != "" {
		project, err := s.visibleProject(ctx, caller, req.GetProject())
		if err != nil {
			return nil, err
		}
		search.ProjectID = project.ID
	}
	rows, err := s.db.Store().SearchTasks(ctx, search)
	if err != nil {
		return nil, internal(ctx, "search tasks", err)
	}
	summaries, err := s.taskSummaries(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.SearchTasksResponse{Tasks: summaries}, nil
}
