"""Verifies access tokens locally with Identity's public keys, so signed-in requests keep
working while Identity is stopped."""

import json
import logging
import os
import threading
import time
from dataclasses import dataclass
from functools import cache

import grpc
import jwt
from cryptography.hazmat.primitives.serialization import load_pem_public_key
from django.conf import settings
from google.protobuf import empty_pb2

from app import clients

log = logging.getLogger(__name__)

# An unknown key id causes at most one call to Identity in this many seconds.
REFRESH_GAP = 10


class InvalidToken(Exception):
    """The token is bad."""


class CannotVerify(Exception):
    """There is no key to check the token with right now."""


@dataclass(frozen=True)
class Caller:
    member_id: str
    roles: tuple
    token: str


def fetch_from_identity():
    reply = clients.identity().GetSigningKeys(empty_pb2.Empty(), timeout=clients.TIMEOUT)
    return {key.kid: key.public_key for key in reply.keys}


class Keys:
    def __init__(self, file, fetch):
        self.file = file
        self.fetch = fetch
        self.keys = {}
        self.lock = threading.Lock()
        self.asked_at = None
        self.answered = False

    def load(self):
        """From Identity, otherwise from the saved copy."""
        if self._refresh():
            return
        try:
            with open(self.file, encoding="utf-8") as saved:
                self._use(json.load(saved))
            log.info("signing keys loaded from the saved copy")
        except (OSError, ValueError):
            log.warning("no signing keys yet; waiting for Identity")

    def _use(self, pems):
        self.keys = {kid: load_pem_public_key(pem.encode()) for kid, pem in pems.items()}

    def _refresh(self):
        """Asks Identity unless it was asked a moment ago. True if it answered."""
        with self.lock:
            now = time.monotonic()
            if self.asked_at is not None and now - self.asked_at < REFRESH_GAP:
                return self.answered
            self.asked_at = now
            try:
                pems = self.fetch()
                self._use(pems)
                self.answered = True
            except (grpc.RpcError, ValueError) as error:
                log.warning("could not fetch signing keys: %s", error)
                self.answered = False
                return False
            self._save(pems)
            return True

    def _save(self, pems):
        # Through a temporary file, so a crash cannot leave half a file.
        temporary = f"{self.file}.{os.getpid()}.tmp"
        try:
            with open(temporary, "w", encoding="utf-8") as out:
                json.dump(pems, out)
            os.replace(temporary, self.file)
        except OSError as error:
            log.warning("could not save the signing keys: %s", error)

    def verify(self, token):
        try:
            kid = jwt.get_unverified_header(token).get("kid")
        except jwt.InvalidTokenError as error:
            raise InvalidToken from error
        if not isinstance(kid, str):
            raise InvalidToken
        if kid not in self.keys:
            answered = self._refresh()
            if kid not in self.keys:
                raise InvalidToken if answered else CannotVerify
        try:
            claims = jwt.decode(
                token,
                self.keys[kid],
                algorithms=["RS256"],
                issuer="forge-identity",
                options={"require": ["exp", "iss", "sub"]},
            )
        except jwt.InvalidTokenError as error:
            raise InvalidToken from error
        # A scoped token comes from a personal access token. Those are for MCP, not the web.
        if "scopes" in claims:
            raise InvalidToken
        return Caller(claims["sub"], tuple(claims.get("roles", [])), token)


@cache
def shared():
    return Keys(settings.KEYS_FILE, fetch_from_identity)
