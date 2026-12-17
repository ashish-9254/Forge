package server

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"tracker/auth"
	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// ListTimeline returns a task's activity, oldest first. Internal entries are shown only to
// Mentors on the project and Admins. Someone who cannot see the task gets the same NotFound as
// for a task that does not exist.
func (s *Server) ListTimeline(ctx context.Context, req *trackerpb.ListTimelineRequest) (*trackerpb.ListTimelineResponse, error) {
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
	limit, err := pageLimit(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	var after *store.TimelineCursor
	if token := req.GetPageToken(); token != "" {
		cursor, err := decodeTimelineCursor(token)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "page_token is not valid")
		}
		after = &cursor
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	seeInternal, err := s.mayReadInternal(ctx, caller, task.ProjectID)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Store().ListTimeline(ctx, store.TimelineFilter{
		TaskID: task.ID, Internal: seeInternal, After: after, Limit: limit + 1, // one more, to know whether a next page exists
	})
	if err != nil {
		return nil, internal(ctx, "list timeline", err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeTimelineCursor(rows[len(rows)-1])
	}
	out, err := s.toTimelineEvents(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListTimelineResponse{Events: out, NextPageToken: next}, nil
}

// mayReadInternal says whether the caller may see internal items of a project: an Admin, or a
// Mentor on it. Someone who is both Mentor and Developer counts as a Mentor.
func (s *Server) mayReadInternal(ctx context.Context, caller auth.Caller, projectID string) (bool, error) {
	if caller.IsAdmin() {
		return true, nil
	}
	roles, err := s.db.Store().ProjectRoles(ctx, projectID, caller.MemberID)
	if err != nil {
		return false, internal(ctx, "read project roles", err)
	}
	return slices.Contains(roles, "mentor"), nil
}

// toTimelineEvents converts entries and fills in the people, from the cache first. A handoff
// entry also gets the receiver's name as to_name, so the screen needs no second call.
func (s *Server) toTimelineEvents(ctx context.Context, rows []store.TimelineRow) ([]*trackerpb.TimelineEvent, error) {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ActorID)
		if to, ok := r.Data["to_id"].(string); ok && r.Type == "handoff" {
			ids = append(ids, to)
		}
	}
	people, err := s.members.Resolve(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "resolve timeline people", err)
	}
	out := make([]*trackerpb.TimelineEvent, 0, len(rows))
	for _, r := range rows {
		if to, ok := r.Data["to_id"].(string); ok && r.Type == "handoff" {
			if person := people[to]; person != nil {
				r.Data["to_name"] = person.GetDisplayName()
			}
		}
		data, err := structpb.NewStruct(r.Data)
		if err != nil {
			return nil, internal(ctx, "convert timeline entry", err)
		}
		out = append(out, &trackerpb.TimelineEvent{
			Id: r.ID, TaskId: r.TaskID, TaskKey: r.TaskKey, Actor: memberOrID(people, r.ActorID),
			Type: r.Type, Data: data, LinkUrl: r.LinkURL, Visibility: visibilityProto(r.Visibility),
			CommentId: r.CommentID, CreatedAt: timestamppb.New(r.CreatedAt),
		})
	}
	return out, nil
}

func visibilityProto(v string) trackerpb.Visibility {
	if v == "internal" {
		return trackerpb.Visibility_VISIBILITY_INTERNAL
	}
	return trackerpb.Visibility_VISIBILITY_PUBLIC
}

// pageLimit turns a requested page size into the one used: 50 when none is given, at most 100.
func pageLimit(size int32) (int, error) {
	switch {
	case size < 0:
		return 0, status.Error(codes.InvalidArgument, "page_size cannot be negative")
	case size == 0:
		return defaultPageSize, nil
	case size > maxPageSize:
		return maxPageSize, nil
	}
	return int(size), nil
}

func encodeTimelineCursor(r store.TimelineRow) string {
	raw := r.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + r.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeTimelineCursor(token string) (store.TimelineCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return store.TimelineCursor{}, err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return store.TimelineCursor{}, errors.New("malformed token")
	}
	when, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return store.TimelineCursor{}, err
	}
	if _, err := uuid.Parse(id); err != nil {
		return store.TimelineCursor{}, err
	}
	return store.TimelineCursor{At: when, ID: id}, nil
}
