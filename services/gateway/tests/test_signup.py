from unittest import mock

import grpc
from django.test import SimpleTestCase

from identity import identity_pb2
from tests import helpers

FORM = {"email": "new@forge.local", "password": "password123", "displayName": "New Person"}


class SignupTest(SimpleTestCase):
    def setUp(self):
        self.identity = mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.identity", self.identity), ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.auth = {"HTTP_AUTHORIZATION": f"Bearer {helpers.token()}"}

    def post(self, path, data, **extra):
        return self.client.post(path, data, content_type="application/json", **extra)

    def test_registering_needs_no_sign_in(self):
        self.identity.Register.return_value = identity_pb2.RegisterResponse()
        self.assertEqual(self.post("/api/auth/register", FORM).status_code, 200)
        message = self.identity.Register.call_args.args[0]
        self.assertEqual((message.email, message.display_name), ("new@forge.local", "New Person"))

    def test_a_right_code_signs_in_and_hides_the_refresh_token(self):
        self.identity.VerifyOtp.return_value = identity_pb2.Session(
            access_token="access", refresh_token="refresh", member={"id": "m1"},
            access_expires_at={"seconds": 1})
        reply = self.post("/api/auth/verify-otp",
                          {"email": FORM["email"], "otp": "123456", "password": "password123"})
        self.assertEqual((reply.status_code, reply.json()["accessToken"]), (200, "access"))
        self.assertNotIn("refreshToken", reply.json())
        self.assertTrue(reply.cookies["forge_refresh"]["httponly"])
        self.assertEqual(self.identity.VerifyOtp.call_args.args[0].password, "password123")

    def test_a_wrong_code_and_too_many_mails_keep_their_status(self):
        self.identity.VerifyOtp.side_effect = helpers.Refused(grpc.StatusCode.INVALID_ARGUMENT)
        self.assertEqual(self.post("/api/auth/verify-otp", {}).status_code, 400)
        self.identity.Register.side_effect = helpers.Refused(grpc.StatusCode.RESOURCE_EXHAUSTED)
        self.assertEqual(self.post("/api/auth/register", FORM).status_code, 429)

    def test_an_unknown_field_never_reaches_identity(self):
        reply = self.post("/api/auth/register", {**FORM, "roles": ["ROLE_ADMIN"]})
        self.assertEqual(reply.status_code, 400)
        self.identity.Register.assert_not_called()

    def test_adding_an_email_needs_sign_in_and_acts_as_the_caller(self):
        form = {"email": FORM["email"], "password": "password123"}
        self.assertEqual(self.post("/api/auth/add-email", form).status_code, 401)
        self.identity.AddEmailPassword.return_value = identity_pb2.RegisterResponse()
        self.assertEqual(self.post("/api/auth/add-email", form, **self.auth).status_code, 200)
        sent = dict(self.identity.AddEmailPassword.call_args.kwargs["metadata"])
        self.assertEqual(sent["authorization"], self.auth["HTTP_AUTHORIZATION"])
