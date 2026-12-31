"""Standup, Nudge and the daily schedule, against a fake Tracker and Chat."""

import asyncio
from concurrent import futures
from datetime import datetime, timedelta, timezone
from zoneinfo import ZoneInfo

import grpc

from backend import Backend
from bot import Bot
from conftest import AMAN, FakeIdentity, FakeTracker
from llm import LLMError
from nudge import Nudge, reason
from schedule import next_time
from standup import Standup
from stubs import chat_pb2, chat_pb2_grpc, identity_pb2_grpc, member_pb2, tracker_pb2 as pb
from stubs import tracker_pb2_grpc

ZONE = ZoneInfo("Asia/Kolkata")
NOW = datetime.now(timezone.utc)


def _task(key="CHK-1", state=pb.TASK_STATE_IN_PROGRESS, days_old=0):
    assignee = member_pb2.MemberSummary(id=AMAN, display_name="Aman", active=True)
    task = pb.TaskSummary(key=key, title="Draw", state=state, assignee=assignee)
    task.updated_at.FromDatetime(NOW - timedelta(days=days_old))
    return task


class ScheduledTracker(FakeTracker):
    def __init__(self, tasks=(), activity=(), commented=False):
        super().__init__()
        self.tasks, self.activity, self.commented = list(tasks), list(activity), commented

    def ListProjects(self, request, context):
        return pb.ListProjectsResponse(projects=[pb.Project(id="p1", key="CHK", name="Maps")])

    def ListTasks(self, request, context):
        found = [t for t in self.tasks if t.state in request.states]
        return pb.ListTasksResponse(tasks=found)

    def ListProjectActivity(self, request, context):
        return pb.ListProjectActivityResponse(events=self.activity)

    def ListComments(self, request, context):
        comment = pb.Comment(id="old")
        comment.created_at.FromDatetime(NOW)
        return pb.ListCommentsResponse(comments=[comment] if self.commented else [])

    def StartAgentRun(self, request, context):
        self._seen(request, context)
        return pb.AgentRun(id="run-1")

    def RecordToolCall(self, request, context):
        return pb.google_dot_protobuf_dot_empty__pb2.Empty()

    def FinishAgentRun(self, request, context):
        self._seen(request, context)
        return pb.AgentRun(id="run-1")

    def AddComment(self, request, context):
        self._seen(request, context)
        return pb.Comment(id="c1")


class FakeChat(chat_pb2_grpc.ChatServiceServicer):
    def __init__(self):
        self.posts = []

    def PostBotMessage(self, request, context):
        self.posts.append(request)
        return chat_pb2.Message(id="m1")


class BrokenLLM:
    model = "broken"

    async def ask(self, system, user):
        raise LLMError("no key")


def _run(tracker, make_agent):
    chat = FakeChat()
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    identity_pb2_grpc.add_IdentityServiceServicer_to_server(FakeIdentity(), server)
    tracker_pb2_grpc.add_TrackerServiceServicer_to_server(tracker, server)
    chat_pb2_grpc.add_ChatServiceServicer_to_server(chat, server)
    address = f"127.0.0.1:{server.add_insecure_port('127.0.0.1:0')}"
    server.start()

    async def go():
        bot = Bot(Backend(address, address), address, "forge_pat_bot")
        await make_agent(bot, address).run()

    try:
        asyncio.run(go())
    finally:
        server.stop(None)
    return chat


def _sent(tracker, kind):
    return [r for r in tracker.requests if isinstance(r, kind)]


def test_the_next_run_is_today_or_tomorrow():
    nine = datetime(2027, 1, 1, 9, 0, tzinfo=ZONE)
    assert next_time(nine, "10:00").day == 1
    assert next_time(nine, "09:00").day == 2


def test_who_gets_a_nudge():
    today = NOW.date()
    overdue = _task()
    overdue.due_date.year, overdue.due_date.month, overdue.due_date.day = 2020, 1, 1

    assert reason(overdue, NOW, today).startswith("overdue")
    assert reason(_task(days_old=4), NOW, today).startswith("unchanged")
    assert reason(_task(days_old=1), NOW, today) is None
    assert reason(_task(state=pb.TASK_STATE_BLOCKED, days_old=4), NOW, today) is None
    assert reason(_task(state=pb.TASK_STATE_BLOCKED, days_old=6), NOW, today).startswith("blocked")
    assert reason(_task(state=pb.TASK_STATE_IN_REVIEW, days_old=9), NOW, today) is None


def test_nudge_mentions_the_assignee_and_works_without_the_model():
    tracker = ScheduledTracker(tasks=[_task(days_old=4)])

    _run(tracker, lambda bot, _: Nudge(bot, BrokenLLM(), ZONE))

    comment = _sent(tracker, pb.AddCommentRequest)[0]
    assert comment.visibility == pb.VISIBILITY_PUBLIC
    assert list(comment.mentioned_member_ids) == [AMAN]
    assert "CHK-1 is unchanged" in comment.body_md
    assert _sent(tracker, pb.FinishAgentRunRequest)[0].status == pb.RUN_STATUS_SUCCEEDED


def test_nudge_leaves_a_recently_discussed_task_alone():
    tracker = ScheduledTracker(tasks=[_task(days_old=4)], commented=True)

    _run(tracker, lambda bot, _: Nudge(bot, None, ZONE))

    assert tracker.requests == []


def test_standup_posts_what_moved_and_what_is_blocked():
    handed = pb.TimelineEvent(task_key="CHK-2", type="handoff")
    moved = pb.TimelineEvent(task_key="CHK-3", type="state_changed")
    moved.data.update({"from": "todo", "to": "in_progress"})
    chatter = pb.TimelineEvent(task_key="CHK-4", type="comment_added")
    tracker = ScheduledTracker(
        tasks=[_task("CHK-9", pb.TASK_STATE_BLOCKED)], activity=[handed, moved, chatter]
    )

    chat = _run(tracker, lambda bot, address: Standup(bot, address, BrokenLLM(), ZONE))

    text = chat.posts[0].body_md
    assert chat.posts[0].project == "p1"
    assert "CHK-2: handed off" in text and "CHK-3: moved to in progress" in text
    assert "CHK-9 Draw" in text and "CHK-4" not in text
    assert _sent(tracker, pb.StartAgentRunRequest)[0].trigger.startswith("standup:")


def test_standup_is_silent_when_nothing_happened():
    tracker = ScheduledTracker()

    chat = _run(tracker, lambda bot, address: Standup(bot, address, None, ZONE))

    assert chat.posts == [] and tracker.requests == []
