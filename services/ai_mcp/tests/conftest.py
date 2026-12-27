"""Fake Identity and Tracker on a real gRPC server, so a test goes through HTTP, MCP and gRPC."""

import sys
from concurrent import futures
from pathlib import Path

import grpc
import pytest
from starlette.testclient import TestClient

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from config import Config  # noqa: E402
from main import create_app  # noqa: E402
from stubs import (  # noqa: E402
    identity_pb2,
    identity_pb2_grpc,
    member_pb2,
    tracker_pb2 as pb,
    tracker_pb2_grpc,
)

RIYA = "11111111-1111-1111-1111-111111111111"
AMAN = "22222222-2222-2222-2222-222222222222"
AMAR = "33333333-3333-3333-3333-333333333333"

TOKENS = {
    "forge_pat_mentor": [member_pb2.ROLE_MENTOR],
    "forge_pat_bot": [],
}


class FakeIdentity(identity_pb2_grpc.IdentityServiceServicer):
    def ValidatePersonalAccessToken(self, request, context):
        if request.token not in TOKENS:
            context.abort(grpc.StatusCode.UNAUTHENTICATED, "invalid personal access token")
        return identity_pb2.PatClaims(
            member_id=RIYA, roles=TOKENS[request.token], access_token="internal-token"
        )


class FakeTracker(tracker_pb2_grpc.TrackerServiceServicer):
    def __init__(self):
        self.requests = []
        self.metadata = []

    def _seen(self, request, context):
        self.requests.append(request)
        self.metadata.append(dict(context.invocation_metadata()))

    def ListProjectMembers(self, request, context):
        self._seen(request, context)

        def row(member_id, name, role):
            summary = member_pb2.MemberSummary(id=member_id, display_name=name, active=True)
            return pb.ProjectMember(member=summary, role=role)

        return pb.ListProjectMembersResponse(
            members=[
                row(RIYA, "Riya", pb.PROJECT_ROLE_MENTOR),
                row(RIYA, "Riya", pb.PROJECT_ROLE_DEVELOPER),
                row(AMAN, "Aman", pb.PROJECT_ROLE_DEVELOPER),
                row(AMAR, "Amar", pb.PROJECT_ROLE_DEVELOPER),
            ]
        )

    def ListTasks(self, request, context):
        self._seen(request, context)
        task = pb.TaskSummary(
            key="CHK-1", title="Draw the map", state=pb.TASK_STATE_IN_PROGRESS,
            priority=pb.PRIORITY_HIGH, type=pb.TASK_TYPE_BUG,
        )
        return pb.ListTasksResponse(tasks=[task], next_page_token="next")

    def GetTask(self, request, context):
        self._seen(request, context)
        if request.task != "CHK-1":
            context.abort(grpc.StatusCode.NOT_FOUND, "no such task")
        summary = pb.TaskSummary(
            key="CHK-1", title="Draw the map", state=pb.TASK_STATE_IN_REVIEW, milestone_id="m1"
        )
        run = pb.CiRun(workflow=pb.CI_WORKFLOW_AI_REVIEW, status="done", conclusion="passed", stale=True)
        pull = pb.PullRequest(number=7, state=pb.PULL_REQUEST_STATE_READY, ci_runs=[run])
        return pb.Task(summary=summary, project_id="p1", pull_requests=[pull])

    def ListMilestones(self, request, context):
        self._seen(request, context)
        return pb.ListMilestonesResponse(milestones=[pb.Milestone(id="m1", name="Beta")])

    def ListComments(self, request, context):
        self._seen(request, context)
        comment = pb.Comment(id="c1", body_md="Looks good", visibility=pb.VISIBILITY_INTERNAL)
        return pb.ListCommentsResponse(comments=[comment])

    def ListTimeline(self, request, context):
        self._seen(request, context)
        first = 0 if not request.page_token else 100
        events = [pb.TimelineEvent(type=f"e{i}") for i in range(first, first + 100)]
        return pb.ListTimelineResponse(events=events, next_page_token="" if first else "more")


class Forge:
    def __init__(self, client, tracker):
        self.client = client
        self.tracker = tracker

    def post(self, method, params=None, token="forge_pat_mentor"):
        headers = {"Accept": "application/json, text/event-stream"}
        if token:
            headers["Authorization"] = f"Bearer {token}"
        body = {"jsonrpc": "2.0", "id": 1, "method": method, "params": params or {}}
        return self.client.post("/mcp", json=body, headers=headers)

    def call(self, tool, **arguments):
        reply = self.post("tools/call", {"name": tool, "arguments": arguments})
        assert reply.status_code == 200, reply.text
        return reply.json()["result"]


def _serve(tracker):
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    identity_pb2_grpc.add_IdentityServiceServicer_to_server(FakeIdentity(), server)
    tracker_pb2_grpc.add_TrackerServiceServicer_to_server(tracker, server)
    port = server.add_insecure_port("127.0.0.1:0")
    server.start()
    return server, f"127.0.0.1:{port}"


@pytest.fixture
def forge():
    tracker = FakeTracker()
    server, address = _serve(tracker)
    app = create_app(Config(address, address, "127.0.0.1", 0, ["testserver"]))
    with TestClient(app) as client:
        yield Forge(client, tracker)
    server.stop(None)
