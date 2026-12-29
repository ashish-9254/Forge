from unittest import mock

from django.test import SimpleTestCase
from google.protobuf import empty_pb2

from chat import chat_pb2
from identity import member_pb2
from tests import helpers
from tracker import tracker_pb2


class TaskPageTest(SimpleTestCase):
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

    def send(self, method, path, data=None):
        call = getattr(self.client, method)
        return call(path, data or {}, content_type="application/json", **self.auth)

    def test_the_task_shows_presence_and_still_loads_without_chat(self):
        summary = tracker_pb2.TaskSummary(assignee=member_pb2.MemberSummary(id="m2"))
        self.tracker.GetTask.return_value = tracker_pb2.Task(summary=summary)
        self.chat.GetPresence.return_value = chat_pb2.GetPresenceResponse(presence=[
            chat_pb2.Presence(member_id="m2", status=chat_pb2.PRESENCE_STATUS_ONLINE)])
        reply = self.client.get("/api/tasks/CHK-1", **self.auth)
        self.assertIs(reply.json()["assigneeOnline"], True)

        self.chat.GetPresence.side_effect = helpers.Down()
        reply = self.client.get("/api/tasks/CHK-1", **self.auth)
        self.assertEqual((reply.status_code, reply.json()["assigneeOnline"]), (200, None))

    def test_the_address_wins_over_the_body(self):
        self.tracker.AddComment.return_value = tracker_pb2.Comment()
        reply = self.send("post", "/api/tasks/CHK-1/comments",
                          {"task": "NB-7", "bodyMd": "hi", "visibility": "VISIBILITY_INTERNAL"})
        self.assertEqual(reply.status_code, 201)
        message = self.tracker.AddComment.call_args.args[0]
        self.assertEqual((message.task, message.visibility),
                         ("CHK-1", tracker_pb2.VISIBILITY_INTERNAL))

    def test_removing_things_answers_with_no_content(self):
        self.tracker.RemoveDependency.return_value = empty_pb2.Empty()
        reply = self.send("delete", "/api/tasks/CHK-2/blockers/CHK-1")
        self.assertEqual(reply.status_code, 204)
        message = self.tracker.RemoveDependency.call_args.args[0]
        self.assertEqual((message.blocker, message.blocked), ("CHK-1", "CHK-2"))
