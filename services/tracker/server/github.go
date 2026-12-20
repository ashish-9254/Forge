package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"tracker/auth"
	"tracker/domain"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// RecordGithubEvent takes a GitHub webhook body that the Gateway has already checked, and writes
// what it says onto the task timeline. Only the Gateway may call it. It reads pull_request, workflow_run and
// pull_request_review events; ping and every other kind are accepted and ignored. A repeated delivery id
// changes nothing, and nothing is published to the event bus.
func (s *Server) RecordGithubEvent(ctx context.Context, req *trackerpb.RecordGithubEventRequest) (*emptypb.Empty, error) {
	if !auth.IsGateway(ctx) {
		return nil, status.Error(codes.PermissionDenied, "only the gateway can record GitHub events")
	}
	delivery := strings.TrimSpace(req.GetDeliveryId())
	if delivery == "" || len(delivery) > 100 {
		return nil, status.Error(codes.InvalidArgument, "delivery_id is required and at most 100 characters")
	}
	if isGithubEvent(req.GetEventName()) {
		if err := s.recordGithubEvent(ctx, delivery, req.GetEventName(), req.GetPayload()); err != nil {
			return nil, err
		}
	}
	return &emptypb.Empty{}, nil
}

// recordPullRequest links, follows and unlinks nothing: it links a new pull request to the task
// named in its title or branch, and keeps the row and the timeline up to date after that.
func (s *Server) recordPullRequest(ctx context.Context, delivery string, payload []byte) error {
	ev, err := domain.ParsePullRequestEvent(payload)
	if err != nil {
		return invalidArgument(err)
	}
	corrID := auth.CorrelationID(ctx)
	ignore := func(reason string) {
		slog.Info("ignored GitHub pull request event", "reason", reason, "repo", ev.Repo, "pull_request", ev.Number, "delivery", delivery, "correlation_id", corrID)
	}

	project, err := s.db.Store().FindProjectByRepo(ctx, ev.Repo)
	if errors.Is(err, store.ErrNotFound) {
		ignore("no project uses this repository")
		return nil
	}
	if err != nil {
		return internal(ctx, "find project by repository", err)
	}
	if project.Status == "archived" {
		ignore("the project is archived")
		return nil
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		existing, err := tx.FindPullRequest(ctx, project.ID, ev.Number)
		known := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}

		taskID := existing.TaskID // a pull request stays with the first task it linked to
		if !known {
			if ev.Closed {
				ignore("a closed pull request that was never linked")
				return nil
			}
			number, ok := domain.TaskNumberIn(project.Key, ev.Title, ev.Branch)
			if !ok {
				ignore("no task key of this project in the title or branch")
				return nil
			}
			task, err := tx.FindTaskByKey(ctx, project.Key, number)
			if errors.Is(err, store.ErrNotFound) {
				ignore("the task named in the title or branch does not exist")
				return nil
			}
			if err != nil {
				return err
			}
			taskID = task.ID
		}

		next := domain.NextPullRequestState(ev, existing.State)
		headChanged := known && existing.HeadSHA != ev.HeadSHA
		stateChanged := known && existing.State != next
		unchanged := known && !headChanged && !stateChanged &&
			existing.Title == ev.Title && existing.Branch == ev.Branch && existing.URL == ev.URL
		if unchanged {
			return nil
		}
		fresh, err := tx.MarkProcessed(ctx, delivery)
		if err != nil {
			return err
		}
		if !fresh {
			return nil // this delivery was handled before
		}

		pr := store.PullRequest{
			ID: existing.ID, TaskID: taskID, ProjectID: project.ID, Number: ev.Number, URL: ev.URL,
			Title: ev.Title, Branch: ev.Branch, State: next, HeadSHA: ev.HeadSHA,
		}
		if known {
			err = tx.UpdatePullRequest(ctx, pr)
		} else {
			pr.ID = uuid.NewString()
			err = tx.InsertPullRequest(ctx, pr)
		}
		if err != nil {
			return err
		}
		kind := domain.PullRequestMilestone(ev, !known, stateChanged, headChanged)
		if kind == "" {
			return nil
		}
		return tx.AddTimelineEntry(ctx, store.TimelineEntry{
			TaskID: taskID, Type: kind, LinkURL: ev.URL, // no actor: it came from GitHub
			Data: map[string]any{"number": ev.Number, "title": ev.Title, "state": next, "head_sha": ev.HeadSHA, "branch": ev.Branch},
		})
	})
	if err != nil {
		return failed(ctx, "record GitHub pull request event", err)
	}
	return nil
}
