from unittest import mock

from django.test import SimpleTestCase

from chat import chat_pb2
from tests import helpers
from tracker import tracker_pb2


class LookupsTest(SimpleTestCase):
    def setUp(self):
        self.tracker, self.chat = mock.Mock(), mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.tracker", self.tracker),
                              ("app.clients.chat", self.chat), ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.auth = {"HTTP_AUTHORIZATION": f"Bearer {helpers.token()}"}

    def get(self, path):
        return self.client.get(path, **self.auth)

    def test_search_passes_the_query(self):
        self.tracker.SearchTasks.return_value = tracker_pb2.SearchTasksResponse()
        self.assertEqual(self.get("/api/search?query=map&project=CHK&limit=5").json(), {"tasks": []})
        message = self.tracker.SearchTasks.call_args.args[0]
        self.assertEqual((message.query, message.project, message.limit), ("map", "CHK", 5))

    def test_activity_takes_the_project_from_the_address(self):
        self.tracker.ListProjectActivity.return_value = tracker_pb2.ListProjectActivityResponse()
        reply = self.get("/api/projects/CHK/activity?since=2026-01-01T00:00:00Z&pageSize=10")
        self.assertEqual(reply.status_code, 200)
        message = self.tracker.ListProjectActivity.call_args.args[0]
        self.assertEqual((message.project, message.page_size), ("CHK", 10))
        self.assertGreater(message.since.seconds, 0)

    def test_agent_runs_filter_and_open(self):
        self.tracker.ListAgentRuns.return_value = tracker_pb2.ListAgentRunsResponse()
        self.get("/api/agent-runs?agent=AGENT_KIND_TRIAGE&task=CHK-1")
        message = self.tracker.ListAgentRuns.call_args.args[0]
        self.assertEqual((message.agent, message.task),
                         (tracker_pb2.AGENT_KIND_TRIAGE, "CHK-1"))
        self.tracker.GetAgentRun.return_value = tracker_pb2.AgentRun(id="r1")
        self.assertEqual(self.get("/api/agent-runs/r1").json()["id"], "r1")

    def test_presence_needs_member_ids(self):
        self.assertEqual(self.get("/api/presence").status_code, 400)
        self.chat.GetPresence.return_value = chat_pb2.GetPresenceResponse()
        self.assertEqual(self.get("/api/presence?memberId=a&memberId=b").status_code, 200)
        self.assertEqual(list(self.chat.GetPresence.call_args.args[0].member_ids), ["a", "b"])

    def test_a_bad_value_is_a_bad_request(self):
        self.assertEqual(self.get("/api/agent-runs?agent=NOPE").status_code, 400)
        self.assertEqual(self.get("/api/search?query=a&limit=lots").status_code, 400)
