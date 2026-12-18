package server

import (
	"context"
	"errors"

	"tracker/auth"
	"tracker/domain"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// SubmitForReview moves a task from In Progress to In Review. Only the assignee may, and only with
// acceptance criteria, a GitHub repository on the project and a current pull request. It
// publishes task.submitted_for_review (the AI service marks the PR ready), not task.state_changed.
func (s *Server) SubmitForReview(ctx context.Context, req *trackerpb.SubmitForReviewRequest) (*trackerpb.Task, error) {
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
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	var updated store.Task
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		project, err := lockActive(ctx, tx, task.ProjectID)
		if err != nil {
			return err
		}
		// Work from the task as it is now: someone may have changed it since it was read.
		current, err := tx.FindTaskByID(ctx, task.ID)
		if err != nil {
			return err
		}
		pr, found, err := currentPR(ctx, tx, current.ID)
		if err != nil {
			return err
		}
		err = domain.CheckSubmitForReview(domain.SubmitInput{
			State: current.State, AcceptanceCriteria: current.AcceptanceCriteria,
			HasRepo: project.GithubRepo != "", HasCurrentPR: found,
		}, domain.Actor{IsAssignee: current.AssigneeID == caller.MemberID})
		if err != nil {
			return taskRuleError(err)
		}
		inReview := "in_review"
		updated, err = tx.UpdateTask(ctx, current.ID, store.TaskUpdate{State: &inReview})
		if err != nil {
			return err
		}
		entry := store.TimelineEntry{
			TaskID: current.ID, ActorID: caller.MemberID, Type: "state_changed",
			Data: map[string]any{"from": current.State, "to": updated.State, "pr_number": pr.Number, "head_sha": pr.HeadSHA},
		}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		return tx.AddEvent(ctx, submittedForReview(corrID, current, project.GithubRepo, pr, caller.MemberID))
	})
	if err != nil {
		return nil, failed(ctx, "submit task for review", err)
	}
	return s.taskReply(ctx, updated)
}

// RequestReReview asks for another review after a new push. Only the assignee may, while the task
// is In Review. It republishes task.submitted_for_review with the pull request's current commit.
func (s *Server) RequestReReview(ctx context.Context, req *trackerpb.RequestReReviewRequest) (*trackerpb.Task, error) {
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
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	var latest store.Task
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		project, err := lockActive(ctx, tx, task.ProjectID)
		if err != nil {
			return err
		}
		current, err := tx.FindTaskByID(ctx, task.ID)
		if err != nil {
			return err
		}
		pr, found, err := currentPR(ctx, tx, current.ID)
		if err != nil {
			return err
		}
		covered := false
		if found {
			if covered, err = tx.HasReviewFor(ctx, pr.ID, pr.HeadSHA); err != nil {
				return err
			}
		}
		err = domain.CheckRequestReReview(domain.ReReviewInput{
			State: current.State, HasRepo: project.GithubRepo != "", HasCurrentPR: found, ReviewCoversHead: covered,
		}, domain.Actor{IsAssignee: current.AssigneeID == caller.MemberID})
		if err != nil {
			return taskRuleError(err)
		}
		entry := store.TimelineEntry{
			TaskID: current.ID, ActorID: caller.MemberID, Type: "re_review_requested",
			Data: map[string]any{"pr_number": pr.Number, "head_sha": pr.HeadSHA},
		}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		latest = current
		return tx.AddEvent(ctx, submittedForReview(corrID, current, project.GithubRepo, pr, caller.MemberID))
	})
	if err != nil {
		return nil, failed(ctx, "request re-review", err)
	}
	return s.taskReply(ctx, latest)
}

// ApproveTask moves a task from In Review to Done. Approval is always a person: a Mentor on the
// project or an Admin, never an agent. Approving your own task is allowed and marked. The token
// needs the tasks:approve scope (a normal login has no scope limit). The note goes on the
// timeline and in no event.
func (s *Server) ApproveTask(ctx context.Context, req *trackerpb.ApproveTaskRequest) (*trackerpb.Task, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:approve"); err != nil {
		return nil, err
	}
	ref, err := domain.ParseTaskRef(req.GetTask())
	if err != nil {
		return nil, invalidArgument(err)
	}
	note, err := domain.CleanApprovalNote(req.GetNote())
	if err != nil {
		return nil, invalidArgument(err)
	}
	task, err := s.visibleTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	// The kind comes from the cache (Identity only fills gaps), so this works with Identity stopped.
	people, err := s.members.Resolve(ctx, []string{caller.MemberID})
	if err != nil {
		return nil, internal(ctx, "resolve approver", err)
	}
	callerIsBot := people[caller.MemberID].GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT

	corrID := auth.CorrelationID(ctx)
	var updated store.Task
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, task.ProjectID); err != nil {
			return err
		}
		current, err := tx.FindTaskByID(ctx, task.ID)
		if err != nil {
			return err
		}
		actor, err := actorOn(ctx, tx, caller, current.ProjectID)
		if err != nil {
			return err
		}
		self, err := domain.CheckApprove(domain.ApproveInput{
			State: current.State, AcceptanceCriteria: current.AcceptanceCriteria,
			AssigneeID: current.AssigneeID, ApproverID: caller.MemberID, CallerIsBot: callerIsBot,
		}, actor)
		if err != nil {
			return taskRuleError(err)
		}
		done := "done"
		updated, err = tx.UpdateTask(ctx, current.ID, store.TaskUpdate{State: &done})
		if err != nil {
			return err
		}
		data := map[string]any{"self_approved": self}
		if note != "" {
			data["note"] = note
		}
		entry := store.TimelineEntry{TaskID: current.ID, ActorID: caller.MemberID, Type: "approved", Data: data}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		ev := events.NewEnvelope("task.approved", corrID)
		ev.Payload = &eventspb.EventEnvelope_TaskApproved{TaskApproved: &eventspb.TaskApproved{
			TaskId: current.ID, ProjectId: current.ProjectID, Key: current.Key(),
			ApproverId: caller.MemberID, SelfApproved: self, // deliberately no note
		}}
		return tx.AddEvent(ctx, ev)
	})
	if err != nil {
		return nil, failed(ctx, "approve task", err)
	}
	return s.taskReply(ctx, updated)
}

// currentPR returns the task's current pull request and whether it has one.
func currentPR(ctx context.Context, tx *store.Store, taskID string) (store.PullRequest, bool, error) {
	pr, err := tx.CurrentPullRequest(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) {
		return store.PullRequest{}, false, nil
	}
	if err != nil {
		return store.PullRequest{}, false, err
	}
	return pr, true, nil
}

// submittedForReview builds the event that tells the AI service to mark the PR ready and start the review.
func submittedForReview(corrID string, task store.Task, repo string, pr store.PullRequest, actorID string) *eventspb.EventEnvelope {
	ev := events.NewEnvelope("task.submitted_for_review", corrID)
	ev.Payload = &eventspb.EventEnvelope_TaskSubmittedForReview{TaskSubmittedForReview: &eventspb.TaskSubmittedForReview{
		TaskId: task.ID, ProjectId: task.ProjectID, Key: task.Key(), GithubRepo: repo,
		PrNumber: int32(pr.Number), HeadSha: pr.HeadSHA, ActorId: actorID,
	}}
	return ev
}
