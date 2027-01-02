from unittest import mock
from urllib.parse import parse_qs, urlparse

import grpc
from django.test import SimpleTestCase, override_settings

from identity import identity_pb2
from tests import helpers


@override_settings(CHANNELI_CLIENT_ID="client")
class ChanneliTest(SimpleTestCase):
    def setUp(self):
        self.identity = mock.Mock()
        patcher = mock.patch("app.clients.identity", return_value=self.identity)
        patcher.start()
        self.addCleanup(patcher.stop)

    def begin(self):
        reply = self.client.get("/api/auth/channeli")
        return parse_qs(urlparse(reply["Location"]).query)["state"][0]

    def callback(self, state):
        return self.client.get("/api/auth/channeli/callback", {"code": "c", "state": state})

    def test_a_good_return_signs_in(self):
        self.identity.ExchangeChanneliCode.return_value = identity_pb2.Session(
            access_token="a", refresh_token="r", member={"id": "m"},
            access_expires_at={"seconds": 1})
        reply = self.callback(self.begin())
        self.assertEqual(reply["Location"], "/")
        self.assertEqual(reply.cookies["forge_refresh"].value, "r")

    def test_a_wrong_state_never_reaches_identity(self):
        self.begin()
        self.assertEqual(self.callback("forged")["Location"], "/?signin=failed")
        self.identity.ExchangeChanneliCode.assert_not_called()

    def test_a_refusal_goes_back_to_the_page(self):
        self.identity.ExchangeChanneliCode.side_effect = helpers.Refused(
            grpc.StatusCode.PERMISSION_DENIED)
        self.assertEqual(self.callback(self.begin())["Location"], "/?signin=deactivated")
