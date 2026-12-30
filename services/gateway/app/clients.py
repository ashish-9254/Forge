"""gRPC connections to the services. A call made for someone carries their own token and the
request's correlation id, so each service applies that person's permissions."""

from functools import cache

import grpc
from django.conf import settings

from chat import chat_pb2_grpc
from identity import identity_pb2_grpc
from tracker import tracker_pb2_grpc

TIMEOUT = 3  # seconds
# gRPC waits longer and longer between attempts to reach a service that is down, up to two
# minutes. This caps the wait, so requests work again soon after the service is back.
OPTIONS = [("grpc.max_reconnect_backoff_ms", 3000)]


def connect(address):
    # Does not connect yet, so the Gateway starts even when the service is down.
    return grpc.insecure_channel(address, options=OPTIONS)


@cache
def identity():
    return identity_pb2_grpc.IdentityServiceStub(connect(settings.IDENTITY_ADDR))


@cache
def tracker():
    return tracker_pb2_grpc.TrackerServiceStub(connect(settings.TRACKER_ADDR))


@cache
def chat():
    return chat_pb2_grpc.ChatServiceStub(connect(settings.CHAT_ADDR))


def metadata(correlation_id, token=None):
    values = [("x-correlation-id", correlation_id)]
    if token:
        values.append(("authorization", f"Bearer {token}"))
    return values
