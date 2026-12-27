"""gRPC clients for Identity and Tracker."""

import logging
from dataclasses import dataclass
from functools import cached_property

import grpc
from mcp.server.mcpserver import Context
from mcp.server.mcpserver.exceptions import ToolError

from stubs import identity_pb2, identity_pb2_grpc, tracker_pb2_grpc

log = logging.getLogger("ai_mcp")

TIMEOUT_SECONDS = 5


@dataclass(frozen=True)
class Caller:
    """The mentor behind an MCP request, as Identity described them."""

    member_id: str
    access_token: str  # short-lived token carrying the PAT's scopes
    correlation_id: str


def caller_of(ctx: Context) -> Caller:
    return ctx.request_context.request.state.caller  # set by auth.PatAuth


class Backend:
    def __init__(self, identity_addr: str, tracker_addr: str):
        self._identity_addr = identity_addr
        self._tracker_addr = tracker_addr

    # Channels are made on first use, inside the running event loop.
    @cached_property
    def _identity(self):
        channel = grpc.aio.insecure_channel(self._identity_addr)
        return identity_pb2_grpc.IdentityServiceStub(channel)

    @cached_property
    def _tracker(self):
        channel = grpc.aio.insecure_channel(self._tracker_addr)
        return tracker_pb2_grpc.TrackerServiceStub(channel)

    async def exchange(self, pat: str, correlation_id: str):
        """Trades a personal access token for PatClaims. Raises grpc.aio.AioRpcError."""
        return await self._identity.ValidatePersonalAccessToken(
            identity_pb2.ValidatePatRequest(token=pat),
            metadata=(("x-correlation-id", correlation_id),),
            timeout=TIMEOUT_SECONDS,
        )

    async def tracker(self, method: str, request, caller: Caller):
        """Calls Tracker as the mentor. Tracker decides what they may see."""
        metadata = (
            ("authorization", f"Bearer {caller.access_token}"),
            ("x-correlation-id", caller.correlation_id),
        )
        try:
            return await getattr(self._tracker, method)(
                request, metadata=metadata, timeout=TIMEOUT_SECONDS
            )
        except grpc.aio.AioRpcError as err:
            raise _tool_error(method, err, caller.correlation_id) from None


def _tool_error(method: str, err: grpc.aio.AioRpcError, correlation_id: str) -> ToolError:
    """Turns a gRPC failure into a message that says what to do."""
    code, detail = err.code(), err.details()
    if code == grpc.StatusCode.NOT_FOUND:
        return ToolError(f"{detail}. Check the key with list_projects or search.")
    if code in (
        grpc.StatusCode.INVALID_ARGUMENT,
        grpc.StatusCode.FAILED_PRECONDITION,
        grpc.StatusCode.PERMISSION_DENIED,
    ):
        return ToolError(detail)
    if code == grpc.StatusCode.DEADLINE_EXCEEDED:
        log.error("%s timed out correlation_id=%s", method, correlation_id)
        # A write may have been saved even though the answer never arrived.
        return ToolError("Tracker did not answer in time. If this was a change, check before retrying.")
    log.error("%s failed correlation_id=%s: %s %s", method, correlation_id, code, detail)
    if code == grpc.StatusCode.UNAVAILABLE:
        return ToolError("Tracker cannot be reached right now. Try again shortly.")
    return ToolError(f"Something went wrong (correlation id {correlation_id}).")
