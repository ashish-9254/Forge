"""The write tools and the prompt, against a Tracker that also accepts changes."""

import grpc
import pytest
from starlette.testclient import TestClient

from config import Config
from conftest import AMAN, RIYA, FakeTracker, Forge, _serve
from main import create_app
from stubs import member_pb2, tracker_pb2 as pb


def _task(**changes):
    summary = pb.TaskSummary(
        key="CHK-1", title=changes.pop("title", "Draw the map"), state=pb.TASK_STATE_TODO,
        priority=pb.PRIORITY_MEDIUM, type=pb.TASK_TYPE_BUG,
    )
    return pb.Task(summary=summary, acceptance_criteria="- [ ] It renders\n2) It zooms", **changes)


class WritableTracker(FakeTracker):
    def GetTask(self, request, context):
        self._seen(request, context)
        return _task()

    def CreateTask(self, request, context):
        self._seen(request, context)
        return _task(title=request.title)

    def UpdateTask(self, request, context):
        self._seen(request, context)
        return _task(title=request.title)

    def Handoff(self, request, context):
        self._seen(request, context)
        to = member_pb2.MemberSummary(id=request.to_member_id, display_name="Aman", active=True)
        if request.note == "refuse":
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "a done task cannot be handed off")
        return pb.HandoffResult(task=_task(), handoff=pb.Handoff(to_member=to, note=request.note))

    def AddComment(self, request, context):
        self._seen(request, context)
        return pb.Comment(id="c9")


@pytest.fixture
def writable():
    tracker = WritableTracker()
    server, address = _serve(tracker)
    app = create_app(Config(address, address, "127.0.0.1", 0, ["testserver"]))
    with TestClient(app) as client:
        yield Forge(client, tracker)
    server.stop(None)


def _sent(forge, kind):
    return [r for r in forge.tracker.requests if isinstance(r, kind)]


def test_create_task_turns_names_into_ids(writable):
    result = writable.call("create_task", project="CHK", title="New", type="chore", reviewer="riya")

    assert result["structuredContent"]["summary"] == "Created CHK-1 in todo: New"
    assert _sent(writable, pb.CreateTaskRequest)[0].reviewer_id == RIYA


def test_update_task_sends_only_what_was_given_then_hands_off(writable):
    out = writable.call("update_task", task="CHK-1", title="Better", due_date="none", assignee="aman")

    assert out["structuredContent"]["changed"] == []  # the handoff reply in this fake is the old task
    sent = _sent(writable, pb.UpdateTaskRequest)[0]
    assert sent.title == "Better" and sent.HasField("due_date") and sent.due_date.year == 0
    assert not sent.HasField("priority") and not sent.HasField("reviewer_id")
    assert _sent(writable, pb.HandoffRequest)[0].to_member_id == AMAN


def test_a_bad_name_changes_nothing(writable):
    result = writable.call("update_task", task="CHK-1", title="Better", assignee="nobody")

    assert result["isError"]
    assert _sent(writable, pb.UpdateTaskRequest) == []


def test_a_failed_handoff_says_what_was_applied(writable):
    result = writable.call(
        "update_task", task="CHK-1", title="Better", assignee="aman", handoff_note="refuse"
    )

    text = result["content"][0]["text"]
    assert result["isError"] and "Applied: title" in text and "cannot be handed off" in text


def test_in_review_and_done_cannot_be_set(writable):
    for state in ("in_review", "done"):
        assert writable.call("update_task", task="CHK-1", state=state)["isError"]
    assert writable.tracker.requests == []


def test_add_comment_needs_a_visibility(writable):
    assert writable.call("add_comment", task="CHK-1", body="Hi")["isError"]
    writable.call("add_comment", task="CHK-1", body="Hi", visibility="internal", mentions=["riya"])

    sent = _sent(writable, pb.AddCommentRequest)[0]
    assert sent.visibility == pb.VISIBILITY_INTERNAL
    assert list(sent.mentioned_member_ids) == [RIYA]


def test_handoff_reports_who_and_where(writable):
    out = writable.call("handoff", task="CHK-1", developer="aman", note="Yours")["structuredContent"]

    assert out["summary"] == "CHK-1 handed to Aman, now todo"
    assert out["handoff"]["note"] == "Yours"


def test_the_review_prompt_numbers_the_criteria(writable):
    reply = writable.post("prompts/get", {"name": "review_task", "arguments": {"task": "CHK-1"}})

    text = reply.json()["result"]["messages"][0]["content"]["text"]
    assert "1. It renders\n2. It zooms" in text
    assert "Do not approve" in text
    assert "No pull request is linked." in text
    assert "Looks good" in text
