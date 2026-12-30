package server

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	"tracker/domain"
	"tracker/events"
	eventspb "tracker/gen/go/events"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
)

var errNoSuchTask = status.Error(codes.NotFound, "no such task")

// CreateTask is for admins and the project's mentors. The task, its timeline entry and its
// task.created event are saved in one transaction, so a refused task never uses up a number.
// There is no assignee: only a handoff assigns.
func (s *Server) CreateTask(ctx context.Context, req *trackerpb.CreateTaskRequest) (*trackerpb.Task, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:write"); err != nil {
		return nil, err
	}
	due, _, err := dateFromProto(req.GetDueDate())
	if err != nil {
		return nil, err
	}
	in, err := domain.ValidateNewTask(domain.NewTask{
		Title: req.GetTitle(), Description: req.GetDescription(), AcceptanceCriteria: req.GetAcceptanceCriteria(),
		Type: taskTypeText(req.GetType()), Priority: priorityText(req.GetPriority()),
		Estimate: req.GetEstimate(), ReviewerID: req.GetReviewerId(), MilestoneID: req.GetMilestoneId(),
		LabelIDs: req.GetLabelIds(),
	})
	if err != nil {
		return nil, invalidArgument(err)
	}
	project, err := s.manageableProject(ctx, caller, req.GetProject())
	if err != nil {
		return nil, err
	}

	corrID := auth.CorrelationID(ctx)
	var created store.Task
	err = s.db.InTx(ctx, func(tx *store.Store) error {
		if _, err := lockActive(ctx, tx, project.ID); err != nil {
			return err
		}
		if err := checkTaskReferences(ctx, tx, project.ID, in); err != nil {
			return err
		}
		task, err := tx.InsertTask(ctx, store.NewTask{
			ID: uuid.NewString(), ProjectID: project.ID, Title: in.Title, Description: in.Description,
			AcceptanceCriteria: in.AcceptanceCriteria, Priority: in.Priority, Type: in.Type,
			ReviewerID: in.ReviewerID, CreatorID: caller.MemberID, MilestoneID: in.MilestoneID,
			DueDate: due, Estimate: int(in.Estimate),
		})
		if err != nil {
			return err
		}
		if err := tx.AddTaskLabels(ctx, task.ID, in.LabelIDs); err != nil {
			return err
		}
		entry := store.TimelineEntry{TaskID: task.ID, ActorID: caller.MemberID, Type: "created"}
		if err := tx.AddTimelineEntry(ctx, entry); err != nil {
			return err
		}
		ev := events.NewEnvelope("task.created", corrID)
		ev.Payload = &eventspb.EventEnvelope_TaskCreated{TaskCreated: &eventspb.TaskCreated{
			TaskId: task.ID, ProjectId: task.ProjectID, Key: task.Key(), Title: task.Title,
			Type: task.Type, Priority: task.Priority, CreatorId: task.CreatorID,
		}}
		if err := tx.AddEvent(ctx, ev); err != nil {
			return err
		}
		created = task
		return nil
	})
	if err != nil {
		return nil, failed(ctx, "create task", err)
	}
	return s.taskReply(ctx, created)
}

// checkTaskReferences makes sure the reviewer, milestone and labels of a new task fit the project.
// These are local reads, so they run inside the transaction without any network call.
func checkTaskReferences(ctx context.Context, tx *store.Store, projectID string, in domain.NewTask) error {
	if in.ReviewerID != "" {
		roles, err := tx.ProjectRoles(ctx, projectID, in.ReviewerID)
		if err != nil {
			return err
		}
		if !slices.Contains(roles, "mentor") {
			return status.Error(codes.InvalidArgument, "the reviewer must be a mentor of this project")
		}
	}
	if in.MilestoneID != "" {
		m, err := tx.FindMilestone(ctx, in.MilestoneID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && m.ProjectID != projectID) {
			return status.Error(codes.InvalidArgument, "that milestone does not belong to this project")
		}
		if err != nil {
			return err
		}
	}
	if len(in.LabelIDs) > 0 {
		n, err := tx.LabelsInProject(ctx, projectID, in.LabelIDs)
		if err != nil {
			return err
		}
		if n != len(in.LabelIDs) {
			return status.Error(codes.InvalidArgument, "every label must belong to this project")
		}
	}
	return nil
}

// GetTask returns a task by id or key to an admin or a member of its project. Anyone else
// gets the same NotFound as for a task that does not exist.
func (s *Server) GetTask(ctx context.Context, req *trackerpb.GetTaskRequest) (*trackerpb.Task, error) {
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
	task, err := s.readableTask(ctx, caller, ref)
	if err != nil {
		return nil, err
	}
	return s.taskReply(ctx, task)
}

// ListTasks lists tasks, most recently updated first. Without a project it covers every
// project the caller belongs to (all of them for an admin).
func (s *Server) ListTasks(ctx context.Context, req *trackerpb.ListTasksRequest) (*trackerpb.ListTasksResponse, error) {
	caller, err := callerFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireScope(caller, "tasks:read"); err != nil {
		return nil, err
	}
	all, err := s.seesAll(ctx, caller)
	if err != nil {
		return nil, err
	}
	filter := store.TaskFilter{MemberID: caller.MemberID, All: all}
	if strings.TrimSpace(req.GetProject()) != "" {
		project, err := s.readableProject(ctx, caller, req.GetProject())
		if err != nil {
			return nil, err
		}
		filter.ProjectID = project.ID
	}
	for _, state := range req.GetStates() {
		text := taskStateText(state)
		if text == "" {
			return nil, status.Error(codes.InvalidArgument, "states contains an unknown state")
		}
		filter.States = append(filter.States, text)
	}
	for _, priority := range req.GetPriorities() {
		text := priorityText(priority)
		if text == "" {
			return nil, status.Error(codes.InvalidArgument, "priorities contains an unknown priority")
		}
		filter.Priorities = append(filter.Priorities, text)
	}
	if filter.AssigneeID, err = domain.CleanID("assignee_id", req.GetAssigneeId()); err != nil {
		return nil, invalidArgument(err)
	}
	if req.GetAssignedToMe() {
		if filter.AssigneeID != "" && filter.AssigneeID != caller.MemberID {
			return nil, status.Error(codes.InvalidArgument, "assignee_id and assigned_to_me name different people")
		}
		filter.AssigneeID = caller.MemberID
	}
	if filter.MilestoneID, err = domain.CleanID("milestone_id", req.GetMilestoneId()); err != nil {
		return nil, invalidArgument(err)
	}
	if filter.ReviewerID, err = domain.CleanID("reviewer_id", req.GetReviewerId()); err != nil {
		return nil, invalidArgument(err)
	}
	for _, raw := range req.GetLabelIds() {
		id, err := domain.CleanID("label_ids", raw)
		if err != nil {
			return nil, invalidArgument(err)
		}
		if id != "" {
			filter.LabelIDs = append(filter.LabelIDs, id)
		}
	}
	if filter.DueBefore, _, err = dateFromProto(req.GetDueBefore()); err != nil {
		return nil, err
	}
	if req.GetUpdatedBefore() != nil {
		before := req.GetUpdatedBefore().AsTime()
		filter.UpdatedBefore = &before
	}

	limit := int(req.GetPageSize())
	switch {
	case limit < 0:
		return nil, status.Error(codes.InvalidArgument, "page_size cannot be negative")
	case limit == 0:
		limit = defaultPageSize
	case limit > maxPageSize:
		limit = maxPageSize
	}
	if token := req.GetPageToken(); token != "" {
		cursor, err := decodeCursor(token)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "page_token is not valid")
		}
		filter.After = &cursor
	}
	filter.Limit = limit + 1 // one more than the page, to know whether there is a next page

	rows, err := s.db.Store().ListTasks(ctx, filter)
	if err != nil {
		return nil, internal(ctx, "list tasks", err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1])
	}
	summaries, err := s.taskSummaries(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &trackerpb.ListTasksResponse{Tasks: summaries, NextPageToken: next}, nil
}

// visibleTask finds a task by id or key and checks the caller may see it.
func (s *Server) visibleTask(ctx context.Context, caller auth.Caller, ref domain.TaskRef) (store.Task, error) {
	st := s.db.Store()
	var task store.Task
	var err error
	if ref.ID != "" {
		task, err = st.FindTaskByID(ctx, ref.ID)
	} else {
		task, err = st.FindTaskByKey(ctx, ref.ProjectKey, ref.Number)
	}
	if errors.Is(err, store.ErrNotFound) {
		return store.Task{}, errNoSuchTask
	}
	if err != nil {
		return store.Task{}, internal(ctx, "find task", err)
	}
	if caller.IsAdmin() {
		return task, nil
	}
	roles, err := st.ProjectRoles(ctx, task.ProjectID, caller.MemberID)
	if err != nil {
		return store.Task{}, internal(ctx, "read project roles", err)
	}
	if len(roles) == 0 {
		return store.Task{}, errNoSuchTask // the same answer as for a missing task
	}
	return task, nil
}

// taskReply builds the full task: labels, people, checklist and dependencies, and the
// pull requests with their latest CI runs and review.
func (s *Server) taskReply(ctx context.Context, t store.Task) (*trackerpb.Task, error) {
	st := s.db.Store()
	labels, err := st.TaskLabels(ctx, []string{t.ID})
	if err != nil {
		return nil, internal(ctx, "read task labels", err)
	}
	subtasks, err := st.Subtasks(ctx, t.ID)
	if err != nil {
		return nil, internal(ctx, "read subtasks", err)
	}
	blocking, err := st.Blocking(ctx, t.ID)
	if err != nil {
		return nil, internal(ctx, "read blocked tasks", err)
	}
	blockedBy, err := st.BlockedBy(ctx, t.ID)
	if err != nil {
		return nil, internal(ctx, "read blocking tasks", err)
	}
	people, err := s.members.Resolve(ctx, []string{t.AssigneeID, t.ReviewerID, t.CreatorID})
	if err != nil {
		return nil, internal(ctx, "resolve task people", err)
	}
	return s.withPullRequests(ctx, toTask(t, labels[t.ID], subtasks, blocking, blockedBy, people))
}

// taskSummaries converts a page of tasks, reading labels and people once for the whole page.
func (s *Server) taskSummaries(ctx context.Context, rows []store.Task) ([]*trackerpb.TaskSummary, error) {
	ids := make([]string, 0, len(rows))
	var assignees []string
	for _, t := range rows {
		ids = append(ids, t.ID)
		if t.AssigneeID != "" {
			assignees = append(assignees, t.AssigneeID)
		}
	}
	labels, err := s.db.Store().TaskLabels(ctx, ids)
	if err != nil {
		return nil, internal(ctx, "read task labels", err)
	}
	people, err := s.members.Resolve(ctx, assignees)
	if err != nil {
		return nil, internal(ctx, "resolve assignees", err)
	}
	out := make([]*trackerpb.TaskSummary, 0, len(rows))
	for _, t := range rows {
		out = append(out, toTaskSummary(t, labels[t.ID], people))
	}
	return out, nil
}
