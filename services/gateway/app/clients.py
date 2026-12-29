"""gRPC connections to the services. A call made for someone carries their own token and the
request's correlation id, so each service applies that person's permissions."""

from functools import cache

import grpc
from django.conf import settings

from chat import chat_pb2_grpc
from identity import identity_pb2_grpc
from tracker import tracker_pb2_grpc

TIMEOUT = 3  # seconds


@cache
def identity():
    # Does not connect yet, so the Gateway starts even when Identity is down.
    channel = grpc.insecure_channel(settings.IDENTITY_ADDR)
    return identity_pb2_grpc.IdentityServiceStub(channel)


@cache
def tracker():
    channel = grpc.insecure_channel(settings.TRACKER_ADDR)
    return tracker_pb2_grpc.TrackerServiceStub(channel)


@cache
def chat():
    channel = grpc.insecure_channel(settings.CHAT_ADDR)
    return chat_pb2_grpc.ChatServiceStub(channel)


def metadata(correlation_id, token=None):
    values = [("x-correlation-id", correlation_id)]
    if token:
        values.append(("authorization", f"Bearer {token}"))
    return values
