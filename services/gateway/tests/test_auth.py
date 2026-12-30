from unittest import mock

import grpc
from django.test import SimpleTestCase
from google.protobuf.timestamp_pb2 import Timestamp

from identity import identity_pb2, member_pb2
from tests import helpers


class AuthTest(SimpleTestCase):
    def setUp(self):
        self.identity = mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.identity", self.identity),
                              ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.session = identity_pb2.Session(
            access_token="access", refresh_token="refresh-secret",
            access_expires_at=Timestamp(seconds=1_800_000_000),
            member=member_pb2.MemberSummary(id="m1", display_name="Riya"),
        )

    def post(self, path, data, **extra):
        return self.client.post(path, data, content_type="application/json", **extra)

    def signed_in(self):
        return {"HTTP_AUTHORIZATION": f"Bearer {helpers.token()}"}

    def test_login_keeps_the_refresh_token_out_of_the_reply(self):
        self.identity.Login.return_value = self.session
        reply = self.post("/api/auth/login", {"email": "r@forge.local", "password": "pw"})

        self.assertEqual(reply.status_code, 200)
        self.assertEqual(reply.json()["accessToken"], "access")
        self.assertNotIn("refresh-secret", reply.content.decode())
        cookie = reply.cookies["forge_refresh"]
        self.assertEqual((cookie.value, cookie["httponly"], cookie["samesite"]),
                         ("refresh-secret", True, "Strict"))

    def test_login_errors(self):
        self.identity.Login.side_effect = helpers.Refused(
            grpc.StatusCode.UNAUTHENTICATED, "wrong email or password")
        data = {"email": "r@forge.local", "password": "no"}
        self.assertEqual(self.post("/api/auth/login", data).status_code, 401)
        self.assertEqual(self.post("/api/auth/login", {}).status_code, 400)
        self.assertEqual(self.client.post("/api/auth/login", data).status_code, 415)

        self.identity.Login.side_effect = helpers.Down()
        with self.assertLogs("app.web", "ERROR"):
            reply = self.post("/api/auth/login", data)
        self.assertEqual(reply.status_code, 503)
        self.assertNotIn("refused", reply.content.decode())

    def test_a_refused_refresh_leaves_the_cookie_alone(self):
        self.identity.RefreshSession.side_effect = helpers.Refused(grpc.StatusCode.UNAUTHENTICATED)
        self.client.cookies["forge_refresh"] = "used-by-the-other-tab"
        reply = self.post("/api/auth/refresh", {})
        self.assertEqual(reply.status_code, 401)
        self.assertNotIn("forge_refresh", reply.cookies)

    def test_logout_that_cannot_revoke_keeps_the_cookie(self):
        self.client.cookies["forge_refresh"] = "live"
        self.identity.Logout.side_effect = helpers.Down()
        with self.assertLogs("app.web", "ERROR"):
            reply = self.post("/api/auth/logout", {}, **self.signed_in())
        self.assertEqual(reply.status_code, 503)
        self.assertNotIn("forge_refresh", reply.cookies)

        self.identity.Logout.side_effect = None
        reply = self.post("/api/auth/logout", {}, **self.signed_in())
        self.assertEqual(reply.status_code, 204)

    def test_me_answers_from_the_token_when_identity_is_down(self):
        self.identity.GetMember.side_effect = helpers.Down()
        reply = self.client.get("/api/me", **self.signed_in())
        self.assertEqual(reply.status_code, 200)
        self.assertEqual((reply.json()["roles"], reply.json()["member"]), (["mentor"], None))
        self.assertEqual(self.client.get("/api/me").status_code, 401)
