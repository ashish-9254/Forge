"""Checks the personal access token on every HTTP request before MCP sees it."""

import logging
import uuid

import grpc
from starlette.responses import JSONResponse

from backend import Backend, Caller
from stubs import member_pb2

log = logging.getLogger("ai_mcp")

PAT_PREFIX = "forge_pat_"
ALLOWED_ROLES = {member_pb2.ROLE_MENTOR, member_pb2.ROLE_ADMIN}


class PatAuth:
    """ASGI middleware. No token is cached, so revoking one works at once."""

    def __init__(self, app, backend: Backend):
        self.app = app
        self.backend = backend

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":
            return await self.app(scope, receive, send)

        correlation_id = str(uuid.uuid4())
        header = dict(scope["headers"]).get(b"authorization", b"").decode("latin-1")
        kind, _, token = header.partition(" ")
        token = token.strip()
        if kind.lower() != "bearer" or not token.startswith(PAT_PREFIX):
            return await _refuse(401, "a Forge personal access token is required")(scope, receive, send)

        try:
            claims = await self.backend.exchange(token, correlation_id)
        except grpc.aio.AioRpcError as err:
            if err.code() == grpc.StatusCode.UNAUTHENTICATED:
                log.warning("refused a token correlation_id=%s", correlation_id)
                return await _refuse(401, "invalid personal access token")(scope, receive, send)
            log.error("token exchange failed correlation_id=%s: %s", correlation_id, err.code())
            return await _refuse(503, "Identity cannot be reached, so tokens cannot be checked")(
                scope, receive, send
            )

        # Agents hold tokens too, but this server is for mentors and admins only.
        if not ALLOWED_ROLES.intersection(claims.roles):
            return await _refuse(403, "only mentors and admins can use this server")(scope, receive, send)

        scope.setdefault("state", {})["caller"] = Caller(
            claims.member_id, claims.access_token, correlation_id
        )
        await self.app(scope, receive, send)


def _refuse(status: int, message: str) -> JSONResponse:
    headers = {"WWW-Authenticate": "Bearer"} if status == 401 else None
    return JSONResponse({"error": message}, status_code=status, headers=headers)
