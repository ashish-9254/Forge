"""Asking GitHub for a review, and the review job."""

import asyncio
import sys
from pathlib import Path

import httpx
import jwt
import pytest
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa

from backend import Backend
from bot import Bot
from conftest import FakeTracker, _serve
from github_app import GitHubApp, GitHubError
from pr_ready import PullRequestReady
from stubs import events_pb2, tracker_pb2 as pb

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "review_job"))
from review import Failed, new_lines, review_body  # noqa: E402

KEY = (
    rsa.generate_private_key(public_exponent=65537, key_size=2048)
    .private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.NoEncryption(),
    )
    .decode()
)


def _github(draft=True, pull_status=200, seen=None):
    def answer(request):
        path = request.url.path
        if seen is not None:
            seen.append(f"{request.method} {path}")
        if path.endswith("/installation"):
            claims = jwt.decode(request.headers["authorization"][7:], options={"verify_signature": False})
            assert claims["iss"] == "42"
            return httpx.Response(200, json={"id": 7})
        if path.endswith("/access_tokens"):
            return httpx.Response(201, json={"token": "installation-token"})
        if request.method == "GET":
            pull = {"state": "open", "draft": draft, "node_id": "PR_x"}
            return httpx.Response(pull_status, json=pull)
        if request.method == "DELETE":
            return httpx.Response(404)
        return httpx.Response(200, json={})

    return GitHubApp("42", KEY, "http://github", transport=httpx.MockTransport(answer))


def test_a_draft_is_marked_ready_and_a_ready_one_labelled():
    seen = []
    assert asyncio.run(_github(seen=seen).request_review("o/r", 3)) == "marked ready for review"
    assert seen[-1] == "POST /graphql"

    seen.clear()
    assert "label" in asyncio.run(_github(draft=False, seen=seen).request_review("o/r", 3))
    assert seen[-2:] == ["DELETE /repos/o/r/issues/3/labels/ai-review", "POST /repos/o/r/issues/3/labels"]


def test_only_a_missing_pull_request_is_final():
    for status, final in ((404, True), (503, False), (401, False)):
        with pytest.raises(GitHubError) as caught:
            asyncio.run(_github(pull_status=status).request_review("o/r", 3))
        assert caught.value.permanent is final


class ReviewTracker(FakeTracker):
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


def test_a_github_outage_is_noted_on_the_task_once_and_retried():
    tracker = ReviewTracker()
    server, address = _serve(tracker)
    event = events_pb2.EventEnvelope(event_id="ev-1")
    sent = event.task_submitted_for_review
    sent.key, sent.github_repo, sent.pr_number = "CHK-1", "o/r", 3

    async def go():
        ready = PullRequestReady(Bot(Backend(address, address), address, "forge_pat_bot"), _github(pull_status=503))
        for _ in range(2):
            with pytest.raises(GitHubError):
                await ready.handle(event)

    try:
        asyncio.run(go())
    finally:
        server.stop(None)
    comments = [r for r in tracker.requests if isinstance(r, pb.AddCommentRequest)]
    assert len(comments) == 1 and "#3" in comments[0].body_md


def test_review_comments_stay_inside_the_diff():
    patch = "@@ -1,2 +10,3 @@\n context\n+added\n-removed\n+also"
    assert new_lines(patch) == {10, 11, 12}

    answer = '{"summary": "Met.", "notes": [{"path": "a.py", "line": 11, "comment": "x"}, {"path": "a.py", "line": 99, "comment": "y"}]}'
    review = review_body(answer, [{"filename": "a.py", "patch": patch}])

    assert review["event"] == "COMMENT"
    assert review["body"].startswith("<!-- forge-review notes=2 -->")
    assert [c["line"] for c in review["comments"]] == [11]
    assert "- a.py: y" in review["body"]
    with pytest.raises(Failed):
        review_body("no", [])
