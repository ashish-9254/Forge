"""Turns Tracker's messages into the JSON the tools return."""

from google.protobuf.json_format import MessageToDict

from stubs import tracker_pb2


def enum_text(enum, value: int) -> str:
    """TASK_STATE_IN_REVIEW becomes in_review."""
    prefix = "".join("_" + c if c.isupper() else c.upper() for c in enum.DESCRIPTOR.name).lstrip("_")
    return enum.Name(value).removeprefix(prefix + "_").lower()


def person(member) -> dict | None:
    if not member.id:
        return None
    out = {"id": member.id, "name": member.display_name}
    if member.display_name and not member.active:
        out["active"] = False
    return out


def date_text(message, field: str) -> str | None:
    if not message.HasField(field):
        return None
    d = getattr(message, field)
    return f"{d.year:04d}-{d.month:02d}-{d.day:02d}"


def time_text(message, field: str) -> str | None:
    if not message.HasField(field):
        return None
    return getattr(message, field).ToJsonString()


def project(p) -> dict:
    return {
        "key": p.key,
        "name": p.name,
        "description": p.description,
        "status": enum_text(tracker_pb2.ProjectStatus, p.status),
        "github_repo": p.github_repo,
        "lead": person(p.lead),
    }


def task_summary(t) -> dict:
    return {
        "key": t.key,
        "title": t.title,
        "state": enum_text(tracker_pb2.TaskState, t.state),
        "priority": enum_text(tracker_pb2.Priority, t.priority),
        "type": enum_text(tracker_pb2.TaskType, t.type),
        "assignee": person(t.assignee),
        "labels": [label.name for label in t.labels],
        "due_date": date_text(t, "due_date"),
        "has_open_blockers": t.has_open_blockers,
    }


def _task_ref(ref) -> dict:
    return {"key": ref.key, "title": ref.title, "state": enum_text(tracker_pb2.TaskState, ref.state)}


def _pull_request(pr) -> dict:
    review = None
    if pr.HasField("latest_review"):
        r = pr.latest_review
        review = {
            "summary": r.summary,
            "notes_count": r.notes_count,
            "url": r.review_url,
            "commit": r.head_sha,
            "stale": r.stale,
        }
    return {
        "number": pr.number,
        "title": pr.title,
        "url": pr.url,
        "branch": pr.branch,
        "state": enum_text(tracker_pb2.PullRequestState, pr.state),
        "commit": pr.head_sha,
        "current": pr.is_current,
        "ci_runs": [
            {
                "workflow": enum_text(tracker_pb2.CiWorkflow, run.workflow),
                "status": run.status,
                "conclusion": run.conclusion,
                "url": run.run_url,
                "stale": run.stale,
            }
            for run in pr.ci_runs
        ],
        "review": review,
    }


def task(t) -> dict:
    out = task_summary(t.summary)
    out |= {
        "description": t.description,
        "acceptance_criteria": t.acceptance_criteria,
        "reviewer": person(t.reviewer),
        "creator": person(t.creator),
        "estimate": t.estimate or None,
        "subtasks": [{"text": s.text, "done": s.done} for s in t.subtasks],
        "blocks": [_task_ref(r) for r in t.blocks],
        "blocked_by": [_task_ref(r) for r in t.blocked_by],
        "pull_requests": [_pull_request(pr) for pr in t.pull_requests],
        "created_at": time_text(t, "created_at"),
    }
    return out


def comment(c) -> dict:
    return {
        "id": c.id,
        "author": person(c.author),
        "visibility": enum_text(tracker_pb2.Visibility, c.visibility),
        "body": c.body_md,
        "deleted": c.deleted,
        "created_at": time_text(c, "created_at"),
    }


def timeline_event(e) -> dict:
    return {
        "type": e.type,
        "actor": person(e.actor),
        "details": MessageToDict(e.data) if e.HasField("data") else {},
        "link": e.link_url,
        "visibility": enum_text(tracker_pb2.Visibility, e.visibility),
        "at": time_text(e, "created_at"),
    }
