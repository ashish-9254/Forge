"""The write tools (scope tasks:write). There are no delete tools.

Every name is turned into an id before anything is changed, so a typo changes nothing.
"""

from typing import Any, Literal

from mcp.server import MCPServer
from mcp.server.mcpserver import Context
from mcp.server.mcpserver.exceptions import ToolError
from mcp.types import ToolAnnotations

import lookup
import view
from backend import Backend, caller_of
from lookup import Priority, TaskType
from stubs import date_pb2, tracker_pb2 as pb

# In Review and Done have their own steps: the developer submits, the mentor approves in Forge.
SettableState = Literal["backlog", "todo", "in_progress", "blocked", "cancelled"]
NONE = "none"  # clears a reviewer, milestone or due date
ADDS = ToolAnnotations(read_only_hint=False, destructive_hint=False, open_world_hint=False)
CHANGES = ToolAnnotations(read_only_hint=False, destructive_hint=True, open_world_hint=False)
COMPARED = (
    "title", "description", "acceptance_criteria", "state", "priority", "type",
    "reviewer", "labels", "due_date", "estimate", "assignee",
)


def _changed(before: pb.Task, after: pb.Task) -> list[str]:
    old, new = view.task(before), view.task(after)
    fields = [name for name in COMPARED if old[name] != new[name]]
    if before.summary.milestone_id != after.summary.milestone_id:
        fields.append("milestone")
    return fields


def register(server: MCPServer, backend: Backend) -> None:
    @server.tool(annotations=ADDS)
    async def create_task(
        ctx: Context,
        project: str,
        title: str,
        type: TaskType,
        description: str = "",
        acceptance_criteria: str = "",
        priority: Priority = "medium",
        reviewer: str | None = None,
        milestone: str | None = None,
        labels: list[str] | None = None,
        due_date: str | None = None,
        estimate: int = 0,
    ) -> dict[str, Any]:
        """Create a task in Backlog. It has no assignee: use handoff to assign it."""
        caller = caller_of(ctx)
        request = pb.CreateTaskRequest(
            project=project,
            title=title,
            type=lookup.type_value(type),
            description=description,
            acceptance_criteria=acceptance_criteria,
            priority=lookup.priority_value(priority),
            estimate=estimate,
        )
        if reviewer:
            request.reviewer_id = await lookup.person_id(backend, caller, reviewer, project)
        if milestone:
            request.milestone_id = await lookup.milestone_id(backend, caller, milestone, project)
        if labels:
            request.label_ids.extend(await lookup.label_ids(backend, caller, labels, project))
        if due_date:
            request.due_date.CopyFrom(lookup.to_date(due_date, "due_date"))
        created = await backend.tracker("CreateTask", request, caller)
        out = view.task(created)
        out["summary"] = f"Created {out['key']} in {out['state']}: {out['title']}"
        return out

    @server.tool(annotations=CHANGES)
    async def update_task(
        ctx: Context,
        task: str,
        title: str | None = None,
        description: str | None = None,
        acceptance_criteria: str | None = None,
        state: SettableState | None = None,
        priority: Priority | None = None,
        type: TaskType | None = None,
        reviewer: str | None = None,
        milestone: str | None = None,
        labels: list[str] | None = None,
        due_date: str | None = None,
        estimate: int | None = None,
        assignee: str | None = None,
        handoff_note: str = "",
    ) -> dict[str, Any]:
        """Change a task. Only the arguments you give are changed.

        "none" clears reviewer, milestone or due_date; labels replaces the whole set; estimate 0
        clears it. assignee hands the task off, after the other changes. In Review and Done cannot
        be set here.
        """
        caller = caller_of(ctx)
        if handoff_note and not assignee:
            raise ToolError("handoff_note goes with an assignee.")
        before = await backend.tracker("GetTask", pb.GetTaskRequest(task=task), caller)
        project = before.summary.key.rsplit("-", 1)[0]

        fields: dict[str, Any] = {}
        texts = {"title": title, "description": description, "acceptance_criteria": acceptance_criteria}
        fields |= {name: value for name, value in texts.items() if value is not None}
        if state:
            fields["state"] = lookup.state_value(state)
        if priority:
            fields["priority"] = lookup.priority_value(priority)
        if type:
            fields["type"] = lookup.type_value(type)
        if reviewer is not None:
            fields["reviewer_id"] = (
                "" if reviewer.lower() == NONE
                else await lookup.person_id(backend, caller, reviewer, project)
            )
        if milestone is not None:
            fields["milestone_id"] = (
                "" if milestone.lower() == NONE
                else await lookup.milestone_id(backend, caller, milestone, project)
            )
        if labels is not None:
            fields["label_ids"] = pb.LabelIds(
                ids=await lookup.label_ids(backend, caller, labels, project)
            )
        if due_date is not None:
            fields["due_date"] = (
                date_pb2.Date() if due_date.lower() == NONE
                else lookup.to_date(due_date, "due_date")
            )
        if estimate is not None:
            fields["estimate"] = estimate
        to_member = await lookup.person_id(backend, caller, assignee, project) if assignee else ""
        if not fields and not to_member:
            raise ToolError("Nothing to change: give at least one field or an assignee.")

        after = before
        if fields:
            request = pb.UpdateTaskRequest(task=task, **fields)
            after = await backend.tracker("UpdateTask", request, caller)
        if to_member:
            try:
                result = await backend.tracker(
                    "Handoff",
                    pb.HandoffRequest(task=task, to_member_id=to_member, note=handoff_note),
                    caller,
                )
            except ToolError as err:
                done = _changed(before, after)
                if not done:
                    raise
                raise ToolError(
                    f"Applied: {', '.join(done)}. The handoff was not done: {err}"
                ) from None
            after = result.task

        changed = _changed(before, after)
        out = view.task(after)
        out["changed"] = changed
        out["summary"] = f"{out['key']}: changed {', '.join(changed) or 'nothing'}"
        return out

    @server.tool(annotations=ADDS)
    async def add_comment(
        ctx: Context,
        task: str,
        body: str,
        visibility: Literal["public", "internal"],
        mentions: list[str] | None = None,
    ) -> dict[str, Any]:
        """Comment on a task (markdown). "internal" is seen only by Mentors and Admins.

        mentions are member ids or names; an internal comment can only mention mentors.
        """
        caller = caller_of(ctx)
        request = pb.AddCommentRequest(
            task=task,
            body_md=body,
            visibility=pb.Visibility.Value(f"VISIBILITY_{visibility.upper()}"),
        )
        if mentions:
            found = await backend.tracker("GetTask", pb.GetTaskRequest(task=task), caller)
            project = found.summary.key.rsplit("-", 1)[0]
            for who in mentions:
                request.mentioned_member_ids.append(
                    await lookup.person_id(backend, caller, who, project)
                )
        saved = await backend.tracker("AddComment", request, caller)
        return {
            "summary": f"Added a {visibility} comment to {task}",
            "id": saved.id,
            "visibility": visibility,
            "mentions": [view.person(m) for m in saved.mentions],
        }

    @server.tool(annotations=ADDS)
    async def handoff(ctx: Context, task: str, developer: str, note: str = "") -> dict[str, Any]:
        """Assign a task to a developer of its project. A Backlog task becomes Todo."""
        caller = caller_of(ctx)
        found = await backend.tracker("GetTask", pb.GetTaskRequest(task=task), caller)
        project = found.summary.key.rsplit("-", 1)[0]
        to_member = await lookup.person_id(backend, caller, developer, project)
        result = await backend.tracker(
            "Handoff", pb.HandoffRequest(task=task, to_member_id=to_member, note=note), caller
        )
        record = result.handoff
        key = result.task.summary.key
        state = view.enum_text(pb.TaskState, result.task.summary.state)
        return {
            "summary": f"{key} handed to {record.to_member.display_name}, now {state}",
            "handoff": {
                "from": view.person(record.from_member),
                "to": view.person(record.to_member),
                "note": record.note,
                "at": view.time_text(record, "created_at"),
            },
            "task": key,
            "state": state,
        }
