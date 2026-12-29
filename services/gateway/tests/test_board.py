from unittest import mock

import grpc
from django.test import SimpleTestCase

from tests import helpers
from tracker import tracker_pb2


class BoardTest(SimpleTestCase):
    def setUp(self):
        self.tracker = mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.tracker", self.tracker), ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.token = helpers.token()
        self.auth = {"HTTP_AUTHORIZATION": f"Bearer {self.token}"}

    def send(self, method, path, data):
        call = getattr(self.client, method)
        return call(path, data, content_type="application/json", **self.auth)

    def test_board_filters_reach_tracker_with_the_callers_token(self):
        self.tracker.ListTasks.return_value = tracker_pb2.ListTasksResponse()
        reply = self.client.get(
            "/api/tasks?project=CHK&state=TASK_STATE_TODO&state=TASK_STATE_BLOCKED"
            "&mine=true&dueBefore=2027-01-05", **self.auth)

        self.assertEqual((reply.status_code, reply.json()["tasks"]), (200, []))
        sent = self.tracker.ListTasks.call_args
        message = sent.args[0]
        self.assertEqual((message.project, len(message.states), message.assigned_to_me),
                         ("CHK", 2, True))
        self.assertEqual((message.due_before.year, message.due_before.day), (2027, 5))
        self.assertIn(("authorization", f"Bearer {self.token}"), sent.kwargs["metadata"])

    def test_nonsense_is_refused_before_tracker_is_asked(self):
        for query in ["colour=red", "state=DOING", "dueBefore=soon"]:
            self.assertEqual(self.client.get(f"/api/tasks?{query}", **self.auth).status_code, 400)
        self.assertEqual(self.send("post", "/api/tasks", {"assignee": "x"}).status_code, 400)
        self.assertEqual(self.client.get("/api/tasks").status_code, 401)
        self.assertEqual(self.tracker.method_calls, [])

    def test_the_address_decides_which_task_changes(self):
        self.tracker.UpdateTask.return_value = tracker_pb2.Task()
        reply = self.send("patch", "/api/tasks/CHK-1",
                          {"task": "NB-7", "state": "TASK_STATE_IN_PROGRESS"})
        self.assertEqual(reply.status_code, 200)
        message = self.tracker.UpdateTask.call_args.args[0]
        self.assertEqual(message.task, "CHK-1")
        self.assertFalse(message.HasField("title"))  # what was not sent stays unchanged

    def test_trackers_refusal_reaches_the_page(self):
        self.tracker.Handoff.side_effect = helpers.Refused(
            grpc.StatusCode.PERMISSION_DENIED, "only a mentor can hand off")
        reply = self.send("post", "/api/tasks/CHK-1/handoff", {"toMemberId": "m2"})
        self.assertEqual((reply.status_code, reply.json()["error"]),
                         (403, "only a mentor can hand off"))

    def test_a_project_screen_is_one_reply(self):
        self.tracker.GetProject.return_value = tracker_pb2.Project(key="CHK")
        self.tracker.ListProjectMembers.return_value = tracker_pb2.ListProjectMembersResponse()
        self.tracker.ListMilestones.return_value = tracker_pb2.ListMilestonesResponse()
        self.tracker.ListLabels.return_value = tracker_pb2.ListLabelsResponse()
        reply = self.client.get("/api/projects/CHK", **self.auth).json()
        self.assertEqual(sorted(reply), ["labels", "members", "milestones", "project"])
        self.assertEqual(reply["project"]["key"], "CHK")
