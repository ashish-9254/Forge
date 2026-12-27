"""The read tools (scope tasks:read). Tracker checks the scope and the permissions."""

from typing import Any, Literal

from mcp.server import MCPServer
from mcp.server.mcpserver import Context
from mcp.server.mcpserver.exceptions import ToolError
from mcp.types import ToolAnnotations

import lookup
import view
from backend import Backend, Caller, caller_of
from lookup import Priority, State
from stubs import tracker_pb2 as pb

OPEN_STATES: list[State] = ["backlog", "todo", "in_progress", "in_review", "blocked"]
DEFAULT_LIMIT = 25
MAX_LIMIT = 100
MAX_COMMENTS = 300  # the newest ones
MAX_TIMELINE = 100  # the newest ones
READ_ONLY = ToolAnnotations(read_only_hint=True, open_world_hint=False)


def _clamp(limit: int) -> int:
    return max(1, min(limit, MAX_LIMIT))


def _count(n: int, noun: str, plural: str = "") -> str:
    return f"{n} {noun}" if n == 1 else f"{n} {plural or noun + 's'}"


def register(server: MCPServer, backend: Backend) -> None:
    async def task_page(caller: Caller, request: pb.ListTasksRequest) -> dict[str, Any]:
        reply = await backend.tracker("ListTasks", request, caller)
        more = " (more with next_cursor)" if reply.next_page_token else ""
        return {
            "summary": _count(len(reply.tasks), "task") + more,
            "tasks": [view.task_summary(t) for t in reply.tasks],
            "next_cursor": reply.next_page_token or None,
        }

    @server.tool(annotations=READ_ONLY)
    async def list_projects(
        ctx: Context, status: Literal["active", "archived", "all"] = "active"
    ) -> dict[str, Any]:
        """List the projects you can see."""
        wanted = 0 if status == "all" else pb.ProjectStatus.Value(f"PROJECT_STATUS_{status.upper()}")
        reply = await backend.tracker(
            "ListProjects", pb.ListProjectsRequest(status=wanted), caller_of(ctx)
        )
        return {
            "summary": _count(len(reply.projects), "project"),
            "projects": [view.project(p) for p in reply.projects],
        }

    @server.tool(annotations=READ_ONLY)
    async def list_project_members(ctx: Context, project: str) -> dict[str, Any]:
        """List who is on a project (key like CHK), with their ids and roles."""
        people = list((await lookup.members(backend, caller_of(ctx), project)).values())
        return {"summary": f"{_count(len(people), 'member')} of {project}", "members": people}

    @server.tool(annotations=READ_ONLY)
    async def list_tasks(
        ctx: Context,
        project: str | None = None,
        states: list[State] | None = None,
        priorities: list[Priority] | None = None,
        assignee: str | None = None,
        reviewer: str | None = None,
        labels: list[str] | None = None,
        due_before: str | None = None,
        limit: int = DEFAULT_LIMIT,
        cursor: str | None = None,
    ) -> dict[str, Any]:
        """List tasks, most recently updated first.

        assignee and reviewer take "me", a member id, or a member's name (with project).
        labels are label names (with project) and match any of them. due_before is YYYY-MM-DD.
        """
        caller = caller_of(ctx)
        request = pb.ListTasksRequest(
            project=project or "",
            states=[lookup.state_value(s) for s in states or []],
            priorities=[lookup.priority_value(p) for p in priorities or []],
            page_size=_clamp(limit),
            page_token=cursor or "",
        )
        if assignee:
            request.assignee_id = await lookup.person_id(backend, caller, assignee, project)
        if reviewer:
            request.reviewer_id = await lookup.person_id(backend, caller, reviewer, project)
        if labels:
            if not project:
                raise ToolError("To filter by label, also give the project.")
            request.label_ids.extend(await lookup.label_ids(backend, caller, labels, project))
        if due_before:
            request.due_before.CopyFrom(lookup.to_date(due_before, "due_before"))
        return await task_page(caller, request)

    @server.tool(annotations=READ_ONLY)
    async def my_tasks(
        ctx: Context, states: list[State] | None = None, limit: int = DEFAULT_LIMIT
    ) -> dict[str, Any]:
        """Tasks assigned to you. Without states: everything not done or cancelled."""
        request = pb.ListTasksRequest(
            assigned_to_me=True,
            states=[lookup.state_value(s) for s in states or OPEN_STATES],
            page_size=_clamp(limit),
        )
        return await task_page(caller_of(ctx), request)

    @server.tool(annotations=READ_ONLY)
    async def search(
        ctx: Context, query: str, project: str | None = None, limit: int = DEFAULT_LIMIT
    ) -> dict[str, Any]:
        """Keyword search over task keys, titles and descriptions."""
        request = pb.SearchTasksRequest(query=query, project=project or "", limit=_clamp(limit))
        reply = await backend.tracker("SearchTasks", request, caller_of(ctx))
        return {
            "summary": _count(len(reply.tasks), "match", "matches"),
            "tasks": [view.task_summary(t) for t in reply.tasks],
        }

    @server.tool(annotations=READ_ONLY)
    async def get_task(
        ctx: Context, task: str, include_comments: bool = True, include_timeline: bool = False
    ) -> dict[str, Any]:
        """Everything about one task (key like CHK-142): criteria, people, checklist,
        dependencies, pull requests with CI and review results, comments and timeline."""
        caller = caller_of(ctx)
        found = await backend.tracker("GetTask", pb.GetTaskRequest(task=task), caller)
        out = view.task(found)
        out["summary"] = f"{out['key']} is {out['state']}: {out['title']}"
        out["milestone"] = None
        if found.summary.milestone_id:
            known = await lookup.milestones(backend, caller, found.project_id)
            out["milestone"] = next(
                (m.name for m in known if m.id == found.summary.milestone_id), None
            )
        if include_comments:
            comments, older = await lookup.newest(
                backend, caller, "ListComments",
                pb.ListCommentsRequest(task=task), "comments", MAX_COMMENTS,
            )
            out["comments"] = [view.comment(c) for c in comments]
            out["comments_truncated"] = older
        if include_timeline:
            events, older = await lookup.newest(
                backend, caller, "ListTimeline",
                pb.ListTimelineRequest(task=task), "events", MAX_TIMELINE,
            )
            out["timeline"] = [view.timeline_event(e) for e in events]
            out["timeline_truncated"] = older
        return out
