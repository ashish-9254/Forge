package server

import (
	"context"

	"google.golang.org/protobuf/types/known/timestamppb"

	trackerpb "tracker/gen/go/tracker"
)

// withPullRequests adds a task's pull requests to its reply: the current one first, each with its
// latest run of every workflow and its latest AI review. A run or review is stale when it is
// for a commit other than the pull request's current head.
func (s *Server) withPullRequests(ctx context.Context, reply *trackerpb.Task) (*trackerpb.Task, error) {
	st := s.db.Store()
	prs, err := st.PullRequestsOfTask(ctx, reply.GetSummary().GetId())
	if err != nil {
		return nil, internal(ctx, "read pull requests", err)
	}
	if len(prs) == 0 {
		return reply, nil
	}
	ids := make([]string, 0, len(prs))
	for _, pr := range prs {
		ids = append(ids, pr.ID)
	}
	runs, err := st.LatestCiRuns(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "read pull request runs", err)
	}
	reviews, err := st.LatestReviews(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "read pull request reviews", err)
	}

	for i, pr := range prs {
		view := &trackerpb.PullRequest{
			Id: pr.ID, Number: int32(pr.Number), Url: pr.URL, Title: pr.Title, Branch: pr.Branch,
			State: pullRequestStateProto(pr.State), HeadSha: pr.HeadSHA,
			IsCurrent: i == 0 && isLivePullRequest(pr.State), // live ones are listed first
		}
		for _, run := range runs[pr.ID] {
			view.CiRuns = append(view.CiRuns, &trackerpb.CiRun{
				Id: run.ID, Workflow: ciWorkflowProto(run.Workflow), Status: run.Status, Conclusion: run.Conclusion,
				RunUrl: run.RunURL, HeadSha: run.HeadSHA, Stale: run.HeadSHA != pr.HeadSHA,
			})
		}
		if review, ok := reviews[pr.ID]; ok {
			view.LatestReview = &trackerpb.PrReview{
				Id: review.ID, Summary: review.Summary, NotesCount: int32(review.NotesCount), ReviewUrl: review.ReviewURL,
				HeadSha: review.HeadSHA, Stale: review.HeadSHA != pr.HeadSHA, CreatedAt: timestamppb.New(review.CreatedAt),
			}
		}
		reply.PullRequests = append(reply.PullRequests, view)
	}
	return reply, nil
}

func isLivePullRequest(state string) bool {
	return state == "draft" || state == "open" || state == "ready"
}

func pullRequestStateProto(state string) trackerpb.PullRequestState {
	switch state {
	case "draft":
		return trackerpb.PullRequestState_PULL_REQUEST_STATE_DRAFT
	case "open":
		return trackerpb.PullRequestState_PULL_REQUEST_STATE_OPEN
	case "ready":
		return trackerpb.PullRequestState_PULL_REQUEST_STATE_READY
	case "merged":
		return trackerpb.PullRequestState_PULL_REQUEST_STATE_MERGED
	case "closed":
		return trackerpb.PullRequestState_PULL_REQUEST_STATE_CLOSED
	}
	return trackerpb.PullRequestState_PULL_REQUEST_STATE_UNSPECIFIED
}

func ciWorkflowProto(workflow string) trackerpb.CiWorkflow {
	switch workflow {
	case "ci":
		return trackerpb.CiWorkflow_CI_WORKFLOW_CI
	case "ai_review":
		return trackerpb.CiWorkflow_CI_WORKFLOW_AI_REVIEW
	}
	return trackerpb.CiWorkflow_CI_WORKFLOW_UNSPECIFIED
}
