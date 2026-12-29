from unittest import mock

import grpc
from django.test import SimpleTestCase

from chat import chat_pb2
from tests import helpers


class MessagingTest(SimpleTestCase):
    def setUp(self):
        self.chat = mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.chat", self.chat), ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.auth = {"HTTP_AUTHORIZATION": f"Bearer {helpers.token()}"}

    def post(self, path, data):
        return self.client.post(path, data, content_type="application/json", **self.auth)

    def test_history_pages_and_the_address_names_the_channel(self):
        self.chat.ListMessages.return_value = chat_pb2.ListMessagesResponse()
        reply = self.client.get("/api/channels/c1/messages?beforeSeq=40&limit=20", **self.auth)
        self.assertEqual((reply.status_code, reply.json()["hasMore"]), (200, False))
        message = self.chat.ListMessages.call_args.args[0]
        self.assertEqual((message.channel_id, message.before_seq, message.limit), ("c1", 40, 20))

        self.chat.MarkRead.return_value = chat_pb2.Channel()
        self.post("/api/channels/c1/read", {"channelId": "other", "seq": 7})
        message = self.chat.MarkRead.call_args.args[0]
        self.assertEqual((message.channel_id, message.seq), ("c1", 7))

    def test_a_task_id_finds_its_thread(self):
        self.chat.GetChannel.return_value = chat_pb2.Channel(task_key="CHK-1")
        reply = self.client.get("/api/channels?taskId=t1", **self.auth)
        self.assertEqual(reply.json()["taskKey"], "CHK-1")
        self.assertEqual(self.chat.GetChannel.call_args.args[0].task_id, "t1")

    def test_a_hidden_channel_is_not_found(self):
        self.chat.GetChannel.side_effect = helpers.Refused(grpc.StatusCode.NOT_FOUND,
                                                           "no such channel")
        self.assertEqual(self.client.get("/api/channels/c9", **self.auth).status_code, 404)
