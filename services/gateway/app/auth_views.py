"""Signing in and out. The page keeps the short-lived access token in memory; the refresh
token stays in a cookie that scripts cannot read."""

import grpc
from django.conf import settings
from django.http import HttpResponse, JsonResponse
from google.protobuf.json_format import ParseDict

from app import clients
from app.web import body, error, route, to_json
from identity import identity_pb2

COOKIE = "forge_refresh"
COOKIE_PATH = "/api/auth"
COOKIE_AGE = 30 * 24 * 3600  # Identity decides when the token really expires.
# Identity sends an email before it answers, which takes longer than other calls.
MAIL_TIMEOUT = 10


def session_reply(session):
    data = to_json(session)
    response = JsonResponse(
        {key: data[key] for key in ("accessToken", "accessExpiresAt", "member")}
    )
    response.set_cookie(
        COOKIE,
        session.refresh_token,
        max_age=COOKIE_AGE,
        path=COOKIE_PATH,
        httponly=True,
        secure=settings.COOKIE_SECURE,
        samesite="Strict",
    )
    return response


def signed_out(response):
    response.delete_cookie(COOKIE, path=COOKIE_PATH, samesite="Strict")
    return response


@route("POST", signed_in=False)
def login(request):
    data = body(request) or {}
    email, password = data.get("email"), data.get("password")
    if not isinstance(email, str) or not isinstance(password, str):
        return error(400, "email and password are required")
    session = clients.identity().Login(
        identity_pb2.LoginRequest(email=email, password=password),
        metadata=clients.metadata(request.correlation_id),
        timeout=clients.TIMEOUT,
    )
    return session_reply(session)


@route("POST", signed_in=False)
def register(request):
    """Body: {"email", "password", "displayName"}. Identity emails a code to the address."""
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    reply = clients.identity().Register(
        ParseDict(data, identity_pb2.RegisterRequest()),
        metadata=clients.metadata(request.correlation_id),
        timeout=MAIL_TIMEOUT,
    )
    return JsonResponse(to_json(reply))


@route("POST", signed_in=False)
def verify_otp(request):
    """Body: {"email", "otp", "password"}. A right code signs the person in."""
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    session = clients.identity().VerifyOtp(
        ParseDict(data, identity_pb2.VerifyOtpRequest()),
        metadata=clients.metadata(request.correlation_id),
        timeout=clients.TIMEOUT,
    )
    return session_reply(session)


@route("POST")
def add_email(request):
    """Body: {"email", "password"}. For a signed-in member who has no email login."""
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    reply = clients.identity().AddEmailPassword(
        ParseDict(data, identity_pb2.AddEmailPasswordRequest()),
        metadata=clients.metadata(request.correlation_id, request.caller.token),
        timeout=MAIL_TIMEOUT,
    )
    return JsonResponse(to_json(reply))


@route("POST", signed_in=False)
def refresh(request):
    token = request.COOKIES.get(COOKIE)
    if not token:
        return error(401, "sign in first")
    # A refresh token works once. If two tabs send the same one together, the loser is refused,
    # and it must not delete the cookie: the winner has just put the new token there.
    session = clients.identity().RefreshSession(
        identity_pb2.RefreshSessionRequest(refresh_token=token),
        metadata=clients.metadata(request.correlation_id),
        timeout=clients.TIMEOUT,
    )
    return session_reply(session)


@route("POST")
def logout(request):
    token = request.COOKIES.get(COOKIE)
    if token:
        try:
            clients.identity().Logout(
                identity_pb2.LogoutRequest(refresh_token=token),
                metadata=clients.metadata(request.correlation_id, request.caller.token),
                timeout=clients.TIMEOUT,
            )
        except grpc.RpcError as failure:
            # Already unusable is as good as revoked. Anything else must not look like success.
            if failure.code() != grpc.StatusCode.INVALID_ARGUMENT:
                raise
    return signed_out(HttpResponse(status=204))


@route("GET")
def me(request):
    """The id and roles come from the token, so this still answers when Identity is down."""
    caller = request.caller
    try:
        member = to_json(clients.identity().GetMember(
            identity_pb2.GetMemberRequest(id=caller.member_id),
            metadata=clients.metadata(request.correlation_id, caller.token),
            timeout=clients.TIMEOUT,
        ))
    except grpc.RpcError as failure:
        if failure.code() not in (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED):
            raise
        member = None
    return JsonResponse({"id": caller.member_id, "roles": list(caller.roles), "member": member})
