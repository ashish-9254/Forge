package server

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"tracker/auth"
	"tracker/domain"
	"tracker/store"
)

// isGithubEvent says whether Tracker reads this kind of webhook. Every other kind, ping included, is ignored.
func isGithubEvent(name string) bool {
	switch name {
	case "pull_request", "workflow_run", "pull_request_review":
		return true
	}
	return false
}

func (s *Server) recordGithubEvent(ctx context.Context, delivery, event string, payload []byte) error {
	switch event {
	case "pull_request":
		return s.recordPullRequest(ctx, delivery, payload)
	case "workflow_run":
		return s.recordWorkflowRun(ctx, delivery, payload)
	case "pull_request_review":
		return s.recordReview(ctx, delivery, payload)
	}
	return nil
}

func logIgnored(ctx context.Context, event, delivery, repo, reason string) {
	slog.Info("ignored GitHub event", "event", event, "reason", reason, "repo", repo, "delivery", delivery, "correlation_id", auth.CorrelationID(ctx))
}

// projectForRepo returns the active project that owns the repository. When there is none it logs
// why and reports false, which is not an error: GitHub sends events for repositories Forge does not track.
func (s *Server) projectForRepo(ctx context.Context, repo, event, delivery string) (store.Project, bool, error) {
	project, err := s.db.Store().FindProjectByRepo(ctx, repo)
	if errors.Is(err, store.ErrNotFound) {
		logIgnored(ctx, event, delivery, repo, "no project uses this repository")
		return store.Project{}, false, nil
	}
	if err != nil {
		return store.Project{}, false, internal(ctx, "find project by repository", err)
	}
	if project.Status == "archived" {
		logIgnored(ctx, event, delivery, repo, "the project is archived")
		return store.Project{}, false, nil
	}
	return project, true, nil
}

// recordWorkflowRun keeps one row per pull request, commit and workflow (ci or ai_review), and
// puts a ci_result on the timeline when a run finishes with a result. Other workflows are ignored.
func (s *Server) recordWorkflowRun(ctx context.Context, delivery string, payload []byte) error {
	ev, err := domain.ParseWorkflowRunEvent(payload)
	if err != nil {
		return invalidArgument(err)
	}
	if ev.Workflow == "" {
		logIgnored(ctx, "workflow_run", delivery, ev.Repo, "not a workflow Forge records: "+ev.Name)
		return nil
	}
	project, ok, err := s.projectForRepo(ctx, ev.Repo, "workflow_run", delivery)
	if err != nil || !ok {
		return err
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		prs, err := tx.FindPullRequestsForRun(ctx, project.ID, ev.PullNumbers, ev.HeadSHA)
		if err != nil {
			return err
		}
		type change struct {
			pr       store.PullRequest
			existing store.CiRun
			known    bool
		}
		var changes []change
		for _, pr := range prs {
			existing, err := tx.FindCiRun(ctx, pr.ID, ev.HeadSHA, ev.Workflow)
			known := err == nil
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if known && existing.Status == ev.Status && existing.Conclusion == ev.Conclusion && existing.RunURL == ev.RunURL {
				continue
			}
			changes = append(changes, change{pr, existing, known})
		}
		if len(changes) == 0 {
			if len(prs) == 0 {
				logIgnored(ctx, "workflow_run", delivery, ev.Repo, "no linked pull request for this run")
			}
			return nil
		}
		fresh, err := tx.MarkProcessed(ctx, delivery)
		if err != nil {
			return err
		}
		if !fresh {
			return nil // this delivery was handled before
		}

		for _, c := range changes {
			run := store.CiRun{
				ID: c.existing.ID, PullRequestID: c.pr.ID, HeadSHA: ev.HeadSHA, Workflow: ev.Workflow, Status: ev.Status,
				Conclusion: ev.Conclusion, RunURL: ev.RunURL, StartedAt: ev.StartedAt, FinishedAt: ev.FinishedAt,
			}
			if c.known {
				err = tx.UpdateCiRun(ctx, run)
			} else {
				run.ID = uuid.NewString()
				err = tx.InsertCiRun(ctx, run)
			}
			if err != nil {
				return err
			}
			if ev.Status != "done" || ev.Conclusion == "" {
				continue
			}
			err = tx.AddTimelineEntry(ctx, store.TimelineEntry{
				TaskID: c.pr.TaskID, Type: "ci_result", LinkURL: ev.RunURL, // no actor: it came from GitHub
				Data: map[string]any{"workflow": ev.Workflow, "conclusion": ev.Conclusion, "head_sha": ev.HeadSHA, "pull_request": c.pr.Number},
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return failed(ctx, "record GitHub workflow run", err)
	}
	return nil
}

// recordReview stores the AI review of a pull request and puts it on the timeline. A review counts
// only when a bot account submitted it and its body carries the forge-review marker.
func (s *Server) recordReview(ctx context.Context, delivery string, payload []byte) error {
	ev, err := domain.ParseReviewEvent(payload)
	if err != nil {
		return invalidArgument(err)
	}
	summary, notes, ok := domain.AIReview(ev)
	if !ok {
		logIgnored(ctx, "pull_request_review", delivery, ev.Repo, "not the AI review")
		return nil
	}
	project, ok, err := s.projectForRepo(ctx, ev.Repo, "pull_request_review", delivery)
	if err != nil || !ok {
		return err
	}

	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		pr, err := tx.FindPullRequest(ctx, project.ID, ev.PullNumber)
		if errors.Is(err, store.ErrNotFound) {
			logIgnored(ctx, "pull_request_review", delivery, ev.Repo, "the pull request is not linked to a task")
			return nil
		}
		if err != nil {
			return err
		}
		fresh, err := tx.MarkProcessed(ctx, delivery)
		if err != nil {
			return err
		}
		if !fresh {
			return nil // this delivery was handled before
		}
		added, err := tx.InsertPrReview(ctx, store.PrReview{
			ID: uuid.NewString(), PullRequestID: pr.ID, HeadSHA: ev.CommitSHA, Summary: summary,
			NotesCount: notes, ReviewURL: ev.ReviewURL,
		})
		if err != nil || !added {
			return err // not added: the same review URL arrived under another delivery id
		}
		return tx.AddTimelineEntry(ctx, store.TimelineEntry{
			TaskID: pr.TaskID, Type: "agent_review", LinkURL: ev.ReviewURL, // no actor: it came from GitHub
			Data: map[string]any{"summary": summary, "notes_count": notes, "head_sha": ev.CommitSHA, "pull_request": pr.Number},
		})
	})
	if err != nil {
		return failed(ctx, "record GitHub review", err)
	}
	return nil
}
