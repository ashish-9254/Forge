"""Turns the names a person types into the ids Tracker wants, and reads long lists."""

import datetime
import uuid
from collections import deque
from typing import Literal

from mcp.server.mcpserver.exceptions import ToolError

import view
from backend import Backend, Caller
from stubs import date_pb2, tracker_pb2 as pb

State = Literal["backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled"]
Priority = Literal["urgent", "high", "medium", "low"]
TaskType = Literal["feature", "bug", "chore", "docs"]

PAGE_SIZE = 100


def state_value(state: str) -> int:
    return pb.TaskState.Value(f"TASK_STATE_{state.upper()}")


def priority_value(priority: str) -> int:
    return pb.Priority.Value(f"PRIORITY_{priority.upper()}")


def type_value(kind: str) -> int:
    return pb.TaskType.Value(f"TASK_TYPE_{kind.upper()}")


def to_date(text: str, field: str) -> date_pb2.Date:
    try:
        d = datetime.date.fromisoformat(text)
    except ValueError:
        raise ToolError(f"{field} must be a date like 2027-01-31") from None
    return date_pb2.Date(year=d.year, month=d.month, day=d.day)


async def members(backend: Backend, caller: Caller, project: str) -> dict[str, dict]:
    """One entry per person on the project, with every role they hold."""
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


async def person_id(backend: Backend, caller: Caller, who: str, project: str | None) -> str:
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
    people = (await members(backend, caller, project)).values()
    wanted = who.casefold()
    found = [p for p in people if p["name"].casefold() == wanted]
    found = found or [p for p in people if wanted and wanted in p["name"].casefold()]
    if len(found) == 1:
        return found[0]["id"]
    if not found:
        raise ToolError(f'Nobody called "{who}" is on {project}. See list_project_members.')
    choices = ", ".join(f"{p['name']} ({p['id']})" for p in found)
    raise ToolError(f'"{who}" matches several people: {choices}. Use the id.')


async def label_ids(backend: Backend, caller: Caller, names: list[str], project: str) -> list[str]:
    reply = await backend.tracker("ListLabels", pb.ListLabelsRequest(project=project), caller)
    known = {label.name.casefold(): label.id for label in reply.labels}
    missing = [n for n in names if n.casefold() not in known]
    if missing:
        have = ", ".join(label.name for label in reply.labels) or "none"
        raise ToolError(f"Unknown label: {', '.join(missing)}. This project has: {have}.")
    return [known[n.casefold()] for n in names]


async def milestones(backend: Backend, caller: Caller, project: str):
    reply = await backend.tracker(
        "ListMilestones", pb.ListMilestonesRequest(project=project), caller
    )
    return reply.milestones


async def milestone_id(backend: Backend, caller: Caller, name: str, project: str) -> str:
    found = await milestones(backend, caller, project)
    for milestone in found:
        if milestone.name.casefold() == name.strip().casefold():
            return milestone.id
    have = ", ".join(m.name for m in found) or "none"
    raise ToolError(f'Unknown milestone "{name}". This project has: {have}.')


async def newest(
    backend: Backend, caller: Caller, method: str, request, field: str, keep: int
) -> tuple[list, bool]:
    """Tracker pages oldest first, so this reads to the end and keeps the newest items.

    Returns them with True when older ones were left out.
    """
    items: deque = deque(maxlen=keep)
    total = 0
    request.page_size = PAGE_SIZE
    while True:
        reply = await backend.tracker(method, request, caller)
        page = getattr(reply, field)
        items.extend(page)
        total += len(page)
        if not reply.next_page_token:
            return list(items), total > len(items)
        request.page_token = reply.next_page_token
