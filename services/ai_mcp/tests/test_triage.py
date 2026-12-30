"""Triage and its parts, with a fake model and the fake Tracker."""

import asyncio

import grpc
import httpx
import pytest

from backend import Backend
from bot import Bot
from conftest import FakeTracker, _serve
from consumer import deliver
from llm import LLM, LLMError
from stubs import events_pb2, tracker_pb2 as pb
from triage import Triage, parse

GOOD = 'Here: {"type": "bug", "priority": "HIGH", "labels": ["Map", "made-up"], "reason": "It crashes."}'


class AgentTracker(FakeTracker):
    def __init__(self, start_error=None):
        super().__init__()
        self.start_error = start_error

    def StartAgentRun(self, request, context):
        self._seen(request, context)
        if self.start_error:
            context.abort(self.start_error, "refused")
        return pb.AgentRun(id="run-1")

    def RecordToolCall(self, request, context):
        self._seen(request, context)
        return pb.google_dot_protobuf_dot_empty__pb2.Empty()

    def FinishAgentRun(self, request, context):
        self._seen(request, context)
        return pb.AgentRun(id="run-1")

    def ListLabels(self, request, context):
        self._seen(request, context)
        return pb.ListLabelsResponse(labels=[pb.Label(id="l1", name="map")])

    def AddComment(self, request, context):
        self._seen(request, context)
        return pb.Comment(id="c1")


class FakeLLM:
    model = "fake"

    def __init__(self, answer):
        self.answer = answer

    async def ask(self, system, user):
        return self.answer


def _event():
    event = events_pb2.EventEnvelope(event_id="ev-1", correlation_id="corr-1")
    event.task_created.key = "CHK-1"
    return event


def _run_triage(tracker, answer=GOOD):
    server, address = _serve(tracker)

    async def go():
        bot = Bot(Backend(address, address), address, "forge_pat_bot")
        await Triage(bot, FakeLLM(answer)).handle(_event())

    try:
        asyncio.run(go())
    finally:
        server.stop(None)
    return tracker


def _sent(tracker, kind):
    return [r for r in tracker.requests if isinstance(r, kind)]


def test_triage_posts_an_internal_suggestion_and_logs_the_run():
    tracker = _run_triage(AgentTracker())

    comment = _sent(tracker, pb.AddCommentRequest)[0]
    assert comment.visibility == pb.VISIBILITY_INTERNAL
    assert "Priority: high" in comment.body_md and "Labels: map" in comment.body_md
    assert "made-up" not in comment.body_md
    assert _sent(tracker, pb.StartAgentRunRequest)[0].trigger == "ev-1"
    assert [c.tool for c in _sent(tracker, pb.RecordToolCallRequest)] == [
        "get_task", "list_labels", "llm", "add_comment",
    ]
    assert _sent(tracker, pb.FinishAgentRunRequest)[0].status == pb.RUN_STATUS_SUCCEEDED
    assert tracker.metadata[-1]["x-correlation-id"] == "corr-1"


def test_a_repeated_event_posts_nothing():
    tracker = _run_triage(AgentTracker(start_error=grpc.StatusCode.ALREADY_EXISTS))

    assert _sent(tracker, pb.AddCommentRequest) == []


def test_a_useless_answer_is_logged_as_a_failed_run():
    tracker = _run_triage(AgentTracker(), answer="I cannot help with that")

    assert _sent(tracker, pb.AddCommentRequest) == []
    assert _sent(tracker, pb.FinishAgentRunRequest)[0].status == pb.RUN_STATUS_FAILED


def test_an_unreachable_tracker_leaves_the_event_for_later():
    with pytest.raises(grpc.aio.AioRpcError):
        _run_triage(AgentTracker(start_error=grpc.StatusCode.UNAVAILABLE))


def test_parse_refuses_values_that_do_not_exist():
    with pytest.raises(LLMError):
        parse('{"type": "epic", "priority": "high"}', [])


def test_the_model_is_retried_when_it_is_busy_but_not_when_the_key_is_wrong():
    calls = []

    def answer(request):
        calls.append(request)
        if request.headers["authorization"] == "Bearer wrong":
            return httpx.Response(401, text="bad key")
        if len(calls) == 1:
            return httpx.Response(429)
        return httpx.Response(200, json={"choices": [{"message": {"content": "ok"}}]})

    transport = httpx.MockTransport(answer)
    busy = LLM("http://model/v1/", "right", "m", delays=(0,), transport=transport)
    assert asyncio.run(busy.ask("s", "u")) == "ok"
    assert str(calls[-1].url) == "http://model/v1/chat/completions"

    calls.clear()
    with pytest.raises(LLMError):
        asyncio.run(LLM("http://model/v1", "wrong", "m", delays=(0,), transport=transport).ask("s", "u"))
    assert len(calls) == 1


class FakeMessage:
    def __init__(self, body):
        self.body = body
        self.did = None

    async def ack(self):
        self.did = "ack"

    async def nack(self, requeue):
        self.did = f"nack {requeue}"

    async def reject(self, requeue):
        self.did = f"reject {requeue}"


def test_a_message_is_acked_retried_or_dropped():
    async def works(event):
        pass

    async def breaks(event):
        raise RuntimeError("down")

    body = _event().SerializeToString()
    for message, handle, expected in (
        (FakeMessage(body), works, "ack"),
        (FakeMessage(body), breaks, "nack True"),
        (FakeMessage(b"\xff\xff"), works, "reject False"),
    ):
        asyncio.run(deliver(message, handle, retry_seconds=0))
        assert message.did == expected
