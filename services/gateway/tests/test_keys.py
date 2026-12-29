import time

from cryptography.hazmat.primitives.asymmetric import rsa
from django.test import SimpleTestCase

from app.keys import CannotVerify, InvalidToken, Keys
from tests import helpers


class KeysTest(SimpleTestCase):
    def test_saved_keys_verify_while_identity_is_down(self):
        file = helpers.keys_file()
        Keys(file, lambda: {"k1": helpers.PUBLIC}).load()

        restarted = Keys(file, helpers.identity_down)
        restarted.load()
        self.assertEqual(restarted.verify(helpers.token()).roles, ("mentor",))

    def test_bad_tokens_are_refused(self):
        keys = helpers.keys()
        keys.load()
        stranger = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        for token in [
            helpers.token(exp=int(time.time()) - 5),
            helpers.token(iss="someone-else"),
            helpers.token(key=stranger),
            helpers.token(scopes=["tasks:read"]),
            helpers.token(kid="unknown"),
            "not a token",
        ]:
            with self.assertRaises(InvalidToken):
                keys.verify(token)

    def test_an_unknown_key_with_identity_down_is_not_called_invalid(self):
        keys = Keys(helpers.keys_file(), helpers.identity_down)
        with self.assertRaises(CannotVerify):
            keys.verify(helpers.token())
