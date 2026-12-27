"""The read tools (scope tasks:read). Tracker checks the scope and the permissions."""

import datetime
import uuid
from collections import deque
from typing import Any, Literal

from mcp.server import MCPServer
from mcp.server.mcpserver import Context
from mcp.server.mcpserver.exceptions import ToolError
from mcp.types import ToolAnnotations

import view
from backend import Backend, Caller
from stubs import date_pb2, tracker_pb2 as pb

State = Literal["backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled"]
Priority = Literal["urgent", "high", "medium", "low"]

OPEN_STATES: list[State] = ["backlog", "todo", "in_progress", "in_review", "blocked"]
DEFAULT_LIMIT = 25
MAX_LIMIT = 100
MAX_COMMENTS = 300
MAX_TIMELINE = 100  # the newest entries
READ_ONLY = ToolAnnotations(read_only_hint=True, open_world_hint=False)


def _caller(ctx: Context) -> Caller:
    return ctx.request_context.request.state.caller  # set by auth.PatAuth


def _clamp(limit: int) -> int:
    return max(1, min(limit, MAX_LIMIT))


def _count(n: int, noun: str) -> str:
    return f"{n} {noun}" if n == 1 else f"{n} {noun}s"


def _states(states: list[State]) -> list[int]:
    return [pb.TaskState.Value(f"TASK_STATE_{s.upper()}") for s in states]


def _date(text: str) -> date_pb2.Date:
    try:
        d = datetime.date.fromisoformat(text)
    except ValueError:
        raise ToolError("due_before must be a date like 2027-01-31") from None
    return date_pb2.Date(year=d.year, month=d.month, day=d.day)


def register(server: MCPServer, backend: Backend) -> None:
    async def project_members(caller: Caller, project: str) -> dict[str, dict]:
        """One entry per person, with every role they hold."""
        reply = await backend.tracker(
            "ListProjectMembers", pb.ListProjectMembersRequest(project=project), caller
        )
        people: dict[str, dict] = {}
        for row in reply.members:
            entry = people.setdefault(
                row.member.id,
                {
                    "id": row.member.id,
                    "name": row.member.display_name,
                    "roles": [],
                    "active": row.member.active,
                    "flagged": None,
                },
            )
            entry["roles"].append(view.enum_text(pb.ProjectRole, row.role))
            entry["flagged"] = row.flag_reason or entry["flagged"]
        return people

    async def person_id(caller: Caller, who: str, project: str | None) -> str:
        """Accepts "me", a member id, or the name of a member of the project."""
        who = who.strip()
        if who.lower() == "me":
            return caller.member_id
        try:
            return str(uuid.UUID(who))
        except ValueError:
            pass
        if not project:
            raise ToolError('To name a person, also give the project (or use "me" or a member id).')
        people = (await project_members(caller, project)).values()
        wanted = who.casefold()
        found = [p for p in people if p["name"].casefold() == wanted]
        found = found or [p for p in people if wanted and wanted in p["name"].casefold()]
        if len(found) == 1:
            return found[0]["id"]
        if not found:
            raise ToolError(f'Nobody called "{who}" is on {project}. See list_project_members.')
        choices = ", ".join(f"{p['name']} ({p['id']})" for p in found)
        raise ToolError(f'"{who}" matches several people: {choices}. Use the id.')

    async def label_ids(caller: Caller, names: list[str], project: str | None) -> list[str]:
        if not project:
            raise ToolError("To filter by label, also give the project.")
        reply = await backend.tracker("ListLabels", pb.ListLabelsRequest(project=project), caller)
        known = {label.name.casefold(): label.id for label in reply.labels}
        missing = [n for n in names if n.casefold() not in known]
        if missing:
            have = ", ".join(label.name for label in reply.labels) or "none"
            raise ToolError(f"Unknown label: {', '.join(missing)}. This project has: {have}.")
        return [known[n.casefold()] for n in names]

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
            "ListProjects", pb.ListProjectsRequest(status=wanted), _caller(ctx)
        )
        return {
            "summary": _count(len(reply.projects), "project"),
            "projects": [view.project(p) for p in reply.projects],
        }

    @server.tool(annotations=READ_ONLY)
    async def list_project_members(ctx: Context, project: str) -> dict[str, Any]:
        """List who is on a project (key like CHK), with their ids and roles."""
        people = list((await project_members(_caller(ctx), project)).values())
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
        caller = _caller(ctx)
        request = pb.ListTasksRequest(
            project=project or "",
            states=_states(states or []),
            priorities=[pb.Priority.Value(f"PRIORITY_{p.upper()}") for p in priorities or []],
            page_size=_clamp(limit),
            page_token=cursor or "",
        )
        if assignee:
            request.assignee_id = await person_id(caller, assignee, project)
        if reviewer:
            request.reviewer_id = await person_id(caller, reviewer, project)
        if labels:
            request.label_ids.extend(await label_ids(caller, labels, project))
        if due_before:
            request.due_before.CopyFrom(_date(due_before))
        return await task_page(caller, request)

    @server.tool(annotations=READ_ONLY)
    async def my_tasks(
        ctx: Context, states: list[State] | None = None, limit: int = DEFAULT_LIMIT
    ) -> dict[str, Any]:
        """Tasks assigned to you. Without states: everything not done or cancelled."""
        request = pb.ListTasksRequest(
            assigned_to_me=True, states=_states(states or OPEN_STATES), page_size=_clamp(limit)
        )
        return await task_page(_caller(ctx), request)

    @server.tool(annotations=READ_ONLY)
    async def search(
        ctx: Context, query: str, project: str | None = None, limit: int = DEFAULT_LIMIT
    ) -> dict[str, Any]:
        """Keyword search over task keys, titles and descriptions."""
        request = pb.SearchTasksRequest(query=query, project=project or "", limit=_clamp(limit))
        reply = await backend.tracker("SearchTasks", request, _caller(ctx))
        return {
            "summary": _count(len(reply.tasks), "match").replace("matchs", "matches"),
            "tasks": [view.task_summary(t) for t in reply.tasks],
        }

    @server.tool(annotations=READ_ONLY)
    async def get_task(
        ctx: Context, task: str, include_comments: bool = True, include_timeline: bool = False
    ) -> dict[str, Any]:
        """Everything about one task (key like CHK-142): criteria, people, checklist,
        dependencies, pull requests with CI and review results, comments and timeline."""
        caller = _caller(ctx)
        found = await backend.tracker("GetTask", pb.GetTaskRequest(task=task), caller)
        out = view.task(found)
        out["summary"] = f"{out['key']} is {out['state']}: {out['title']}"
        out["milestone"] = None
        if found.summary.milestone_id:
            reply = await backend.tracker(
                "ListMilestones", pb.ListMilestonesRequest(project=found.project_id), caller
            )
            out["milestone"] = next(
                (m.name for m in reply.milestones if m.id == found.summary.milestone_id), None
            )

        if include_comments:
            comments, token = [], ""
            while True:
                page = await backend.tracker(
                    "ListComments",
                    pb.ListCommentsRequest(task=task, page_size=MAX_LIMIT, page_token=token),
                    caller,
                )
                comments += [view.comment(c) for c in page.comments]
                token = page.next_page_token
                if not token or len(comments) >= MAX_COMMENTS:
                    break
            out["comments"] = comments
            out["comments_truncated"] = bool(token)

        if include_timeline:
            # Tracker pages oldest first, so read to the end and keep the newest.
            newest: deque = deque(maxlen=MAX_TIMELINE)
            total, token = 0, ""
            while True:
                page = await backend.tracker(
                    "ListTimeline",
                    pb.ListTimelineRequest(task=task, page_size=MAX_LIMIT, page_token=token),
                    caller,
                )
                newest.extend(view.timeline_event(e) for e in page.events)
                total += len(page.events)
                token = page.next_page_token
                if not token:
                    break
            out["timeline"] = list(newest)
            out["timeline_truncated"] = total > len(newest)
        return out
