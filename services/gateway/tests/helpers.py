"""A throw-away key pair and a fake Identity, so tests need no running service."""

import tempfile
import time
import uuid
from pathlib import Path

import grpc
import jwt
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa

from app.keys import Keys

PRIVATE = rsa.generate_private_key(public_exponent=65537, key_size=2048)
PUBLIC = PRIVATE.public_key().public_bytes(
    serialization.Encoding.PEM, serialization.PublicFormat.SubjectPublicKeyInfo
).decode()


class Down(grpc.RpcError):
    def code(self):
        return grpc.StatusCode.UNAVAILABLE

    def details(self):
        return "connection refused"


class Refused(Down):
    def __init__(self, code, details="refused"):
        self._code, self._details = code, details

    def code(self):
        return self._code

    def details(self):
        return self._details


def token(kid="k1", key=PRIVATE, **claims):
    values = {"sub": str(uuid.uuid4()), "roles": ["mentor"], "iss": "forge-identity",
              "exp": int(time.time()) + 60, **claims}
    return jwt.encode(values, key, algorithm="RS256", headers={"kid": kid})


def keys_file():
    return str(Path(tempfile.mkdtemp()) / "keys.json")


def keys():
    return Keys(keys_file(), lambda: {"k1": PUBLIC})


def identity_down():
    raise Down()
