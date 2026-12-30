package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"tracker/auth"
	"tracker/domain"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

var errNoSuchComment = status.Error(codes.NotFound, "no such comment")

// AddComment writes a comment on a task. Anyone who can see the task may write a public comment;
// internal ones are for Mentors on the project and Admins. The comment, its mentions and its
// timeline entry are saved in one transaction. No event is published and the text goes nowhere else.
func (s *Server) AddComment(ctx context.Context, req *trackerpb.AddCommentRequest) (*trackerpb.Comment, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	ref, err := domain.ParseTaskRef(req.GetTask())
	if err != nil {
		return nil, invalidArgument(err)
	}
	body, err := domain.CleanCommentBody(req.GetBodyMd())
	if err != nil {
		return nil, invalidArgument(err)
	}
	visibility := visibilityText(req.GetVisibility())
	if visibility == "" {
		return nil, status.Error(codes.InvalidArgument, "visibility is required: public or internal")
	}
	mentions, err := domain.CleanMentionIDs(req.GetMentionedMemberIds())
	if err != nil {
		return nil, invalidArgument(err)
	}
	task, err := s.readableTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}

	var saved store.Comment
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		actor, err := actorOn(ctx, tx, caller, task.ProjectID)
		if err != nil {
			return err
		}
		actor.IsTriage = s.isTriageBot(caller)
		if err := domain.CheckAddComment(visibility, actor); err != nil {
			return taskRuleError(err)
		}
		if err := checkMentions(ctx, tx, task.ProjectID, visibility, mentions); err != nil {
			return err
		}
		saved, err = tx.InsertComment(ctx, store.Comment{
			ID: uuid.NewString(), TaskID: task.ID, AuthorID: caller.MemberID, Body: body, Visibility: visibility,
		}, mentions)
		if err != nil {
			return err
		}
		return tx.AddTimelineEntry(ctx, store.TimelineEntry{
			TaskID: task.ID, ActorID: caller.MemberID, Type: "comment_added", Visibility: visibility, CommentID: saved.ID,
			LinkURL: fmt.Sprintf("/tasks/%s#comment-%s", task.Key(), saved.ID),
		})
	})
	if err != nil {
		return nil, failed(ctx, "add comment", err)
	}
	return s.oneComment(ctx, saved)
}

// EditComment changes a comment's text and its mentions. Only the author may. The visibility never changes.
func (s *Server) EditComment(ctx context.Context, req *trackerpb.EditCommentRequest) (*trackerpb.Comment, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the comment id")
	if err != nil {
		return nil, err
	}
	body, err := domain.CleanCommentBody(req.GetBodyMd())
	if err != nil {
		return nil, invalidArgument(err)
	}
	mentions, err := domain.CleanMentionIDs(req.GetMentionedMemberIds())
	if err != nil {
		return nil, invalidArgument(err)
	}
	existing, task, err := s.commentFor(ctx, caller, id)
	if err != nil {
		return nil, err
	}

	var saved store.Comment
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		current, err := tx.FindComment(ctx, existing.ID)
		if err != nil {
			return err
		}
		if err := domain.CheckEditComment(current.AuthorID, caller.MemberID, current.Deleted()); err != nil {
			return taskRuleError(err)
		}
		if err := checkMentions(ctx, tx, task.ProjectID, current.Visibility, mentions); err != nil {
			return err
		}
		saved, err = tx.UpdateComment(ctx, current.ID, body, mentions)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchComment
	case err != nil:
		return nil, failed(ctx, "edit comment", err)
	}
	return s.oneComment(ctx, saved)
}

// DeleteComment blanks a comment but keeps its row. The author or an Admin may. Deleting twice changes nothing.
func (s *Server) DeleteComment(ctx context.Context, req *trackerpb.DeleteCommentRequest) (*emptypb.Empty, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	id, err := parseEntityID(req.GetId(), "the comment id")
	if err != nil {
		return nil, err
	}
	existing, task, err := s.commentFor(ctx, caller, id)
	if err != nil {
		return nil, err
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		current, err := tx.FindComment(ctx, existing.ID)
		if err != nil {
			return err
		}
		actor, err := actorOn(ctx, tx, caller, task.ProjectID)
		if err != nil {
			return err
		}
		if err := domain.CheckDeleteComment(current.AuthorID, caller.MemberID, actor); err != nil {
			return taskRuleError(err)
		}
		if current.Deleted() {
			return nil
		}
		return tx.SoftDeleteComment(ctx, current.ID)
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoSuchComment
	case err != nil:
		return nil, failed(ctx, "delete comment", err)
	}
	return &emptypb.Empty{}, nil
}

// ListComments returns a task's comments, oldest first. Internal comments are shown only to
// Mentors on the project and Admins. Deleted comments appear blank, so a thread keeps its shape.
func (s *Server) ListComments(ctx context.Context, req *trackerpb.ListCommentsRequest) (*trackerpb.ListCommentsResponse, error) {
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
	task, err := s.readableTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	seeInternal, err := s.mayReadInternal(ctx, caller, task.ProjectID)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Store().ListComments(ctx, store.CommentFilter{
		TaskID: task.ID, Internal: seeInternal, After: after, Limit: limit + 1, // one more, to know whether a next page exists
	})
	if err != nil {
		return nil, internal(ctx, "list comments", err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeTimelineCursor(store.TimelineRow{ID: last.ID, CreatedAt: last.CreatedAt}) // the same (time, id) cursor
	}
	out, err := s.toComments(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListCommentsResponse{Comments: out, NextPageToken: next}, nil
}

// commentFor finds a comment and its task and checks the caller may see it. A comment that cannot
// be seen (the task is hidden, or it is internal and the caller is not a Mentor or Admin) gives the
// same NotFound as one that does not exist.
func (s *Server) commentFor(ctx context.Context, caller auth.Caller, id string) (store.Comment, store.Task, error) {
	c, err := s.db.Store().FindComment(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Comment{}, store.Task{}, errNoSuchComment
	}
	if err != nil {
		return store.Comment{}, store.Task{}, internal(ctx, "find comment", err)
	}
	task, err := s.visibleTask(ctx, caller, domain.TaskRef{ID: c.TaskID})
	if status.Code(err) == codes.NotFound {
		return store.Comment{}, store.Task{}, errNoSuchComment
	}
	if err != nil {
		return store.Comment{}, store.Task{}, err
	}
	if c.Visibility == "internal" {
		allowed, err := s.mayReadInternal(ctx, caller, task.ProjectID)
		if err != nil {
			return store.Comment{}, store.Task{}, err
		}
		if !allowed {
			return store.Comment{}, store.Task{}, errNoSuchComment
		}
	}
	return c, task, nil
}

// actorOn says who the caller is on a project, as far as the rules care.
func actorOn(ctx context.Context, tx *store.Store, caller auth.Caller, projectID string) (domain.Actor, error) {
	roles, err := tx.ProjectRoles(ctx, projectID, caller.MemberID)
	if err != nil {
		return domain.Actor{}, err
	}
	return domain.Actor{IsAdmin: caller.IsAdmin(), IsMentor: slices.Contains(roles, "mentor")}, nil
}

// checkMentions makes sure everyone mentioned is a member of the project (a Mentor, for an internal comment).
func checkMentions(ctx context.Context, tx *store.Store, projectID, visibility string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	roles, err := tx.MemberRoles(ctx, projectID, ids)
	if err != nil {
		return err
	}
	if err := domain.CheckMentions(visibility, ids, roles); err != nil {
		return planError(err)
	}
	return nil
}

func (s *Server) oneComment(ctx context.Context, c store.Comment) (*trackerpb.Comment, error) {
	out, err := s.toComments(ctx, []store.Comment{c})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// toComments converts comments and fills in their authors and mentions, from the cache first.
func (s *Server) toComments(ctx context.Context, rows []store.Comment) ([]*trackerpb.Comment, error) {
	ids := make([]string, 0, len(rows))
	for _, c := range rows {
		ids = append(ids, c.ID)
	}
	mentioned, err := s.db.Store().CommentMentions(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "read comment mentions", err)
	}
	var wanted []string
	for _, c := range rows {
		wanted = append(wanted, c.AuthorID)
		wanted = append(wanted, mentioned[c.ID]...)
	}
	people, err := s.members.Resolve(ctx, wanted)
	if err != nil {
		return nil, internal(ctx, "resolve comment people", err)
	}
	out := make([]*trackerpb.Comment, 0, len(rows))
	for _, c := range rows {
		var mentions []*identitypb.MemberSummary
		for _, id := range mentioned[c.ID] {
			mentions = append(mentions, memberOrID(people, id))
		}
		out = append(out, &trackerpb.Comment{
			Id: c.ID, TaskId: c.TaskID, Author: memberOrID(people, c.AuthorID), BodyMd: c.Body,
			Visibility: visibilityProto(c.Visibility), Mentions: mentions,
			CreatedAt: timestamppb.New(c.CreatedAt), EditedAt: optTime(c.EditedAt), Deleted: c.Deleted(),
		})
	}
	return out, nil
}

func optTime(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

// visibilityText returns "" for an unspecified or unknown visibility.
func visibilityText(v trackerpb.Visibility) string {
	switch v {
	case trackerpb.Visibility_VISIBILITY_PUBLIC:
		return "public"
	case trackerpb.Visibility_VISIBILITY_INTERNAL:
		return "internal"
	}
	return ""
}
