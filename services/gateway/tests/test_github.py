import hashlib
import hmac
from unittest import mock

import grpc
from django.test import SimpleTestCase, override_settings
from google.protobuf import empty_pb2

from identity import identity_pb2
from tests import helpers
from tracker import tracker_pb2

PAYLOAD = b'{"action": "opened",  "number": 1}'


def sign(secret, payload):
    return "sha256=" + hmac.new(secret.encode(), payload, hashlib.sha256).hexdigest()


@override_settings(GITHUB_WEBHOOK_SECRET="hook", GATEWAY_SECRET="inside")
class GithubTest(SimpleTestCase):
    def setUp(self):
        self.tracker, self.identity = mock.Mock(), mock.Mock()
        for target, value in [("app.clients.tracker", self.tracker),
                              ("app.clients.identity", self.identity)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.tracker.RecordGithubEvent.return_value = empty_pb2.Empty()

    def deliver(self, signature):
        return self.client.post(
            "/webhooks/github", PAYLOAD, content_type="application/json",
            headers={"X-Hub-Signature-256": signature, "X-GitHub-Delivery": "d1",
                     "X-GitHub-Event": "pull_request"})

    def test_a_signed_webhook_is_forwarded_byte_for_byte(self):
        self.assertEqual(self.deliver(sign("hook", PAYLOAD)).status_code, 204)
        sent = self.tracker.RecordGithubEvent.call_args
        self.assertEqual((sent.args[0].payload, sent.args[0].delivery_id), (PAYLOAD, "d1"))
        self.assertIn(("x-gateway-secret", "inside"), sent.kwargs["metadata"])

    def test_an_unsigned_or_forged_webhook_goes_nowhere(self):
        for signature in ["", sign("wrong", PAYLOAD), sign("hook", b"{}"), "sha256=é"]:
            self.assertEqual(self.deliver(signature).status_code, 401)
        with override_settings(GITHUB_WEBHOOK_SECRET=""):
            self.assertEqual(self.deliver(sign("", PAYLOAD)).status_code, 401)
        self.assertEqual(self.tracker.method_calls, [])

    def test_criteria_use_the_exchanged_token_not_the_pat(self):
        self.identity.ValidatePersonalAccessToken.return_value = identity_pb2.PatClaims(
            access_token="short-lived")
        self.tracker.GetAcceptanceCriteria.return_value = tracker_pb2.AcceptanceCriteria(
            key="CHK-1")
        reply = self.client.get("/api/review/criteria?task=CHK-1&repo=IMG/chakra",
                                headers={"Authorization": "Bearer long-lived"})
        self.assertEqual(reply.json()["key"], "CHK-1")
        metadata = self.tracker.GetAcceptanceCriteria.call_args.kwargs["metadata"]
        self.assertIn(("authorization", "Bearer short-lived"), metadata)

        self.identity.ValidatePersonalAccessToken.side_effect = helpers.Refused(
            grpc.StatusCode.UNAUTHENTICATED, "invalid token")
        reply = self.client.get("/api/review/criteria",
                                headers={"Authorization": "Bearer revoked"})
        self.assertEqual(reply.status_code, 401)
