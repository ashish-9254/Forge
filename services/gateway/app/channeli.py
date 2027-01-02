"""Sign in with Channel i: send the browser to Omniport, and take the code it comes back with.
These are page visits, so failures go back to the sign-in page, not to a JSON error."""

import logging
import secrets
from urllib.parse import urlencode

import grpc
from django.conf import settings
from django.http import HttpResponseRedirect

from app import clients
from app.auth_views import session_reply
from app.web import route
from identity import identity_pb2

log = logging.getLogger(__name__)

STATE_COOKIE = "forge_state"
STATE_PATH = "/api/auth/channeli"
REASONS = {
    grpc.StatusCode.RESOURCE_EXHAUSTED: "busy",
    grpc.StatusCode.PERMISSION_DENIED: "deactivated",
    grpc.StatusCode.FAILED_PRECONDITION: "unavailable",
}


def back(reason=None):
    response = HttpResponseRedirect(f"/?signin={reason}" if reason else "/")
    response.delete_cookie(STATE_COOKIE, path=STATE_PATH, samesite="Lax")
    return response


@route("GET", signed_in=False)
def start(request):
    if not settings.CHANNELI_CLIENT_ID:
        return back("unavailable")
    # The state ties the answer to this browser, so nobody can sign it in as someone else.
    state = secrets.token_urlsafe(24)
    query = urlencode({
        "client_id": settings.CHANNELI_CLIENT_ID,
        "response_type": "code",
        "redirect_uri": settings.CHANNELI_REDIRECT_URI,
        "scope": "read write",
        "state": state,
    })
    response = HttpResponseRedirect(f"{settings.CHANNELI_BASE_URL}/oauth/authorise/?{query}")
    # Lax, not Strict: the browser must send it when Channel i sends the person back.
    response.set_cookie(STATE_COOKIE, state, max_age=600, path=STATE_PATH, httponly=True,
                        secure=settings.COOKIE_SECURE, samesite="Lax")
    return response


@route("GET", signed_in=False)
def callback(request):
    expected = request.COOKIES.get(STATE_COOKIE, "")
    code = request.GET.get("code", "")
    if not code or not expected or not secrets.compare_digest(
            expected.encode(), request.GET.get("state", "").encode()):
        return back("failed")
    try:
        session = clients.identity().ExchangeChanneliCode(
            identity_pb2.ExchangeChanneliCodeRequest(
                code=code, redirect_uri=settings.CHANNELI_REDIRECT_URI),
            metadata=clients.metadata(request.correlation_id),
            timeout=15,
        )
    except grpc.RpcError as failure:
        log.warning("%s channel i sign-in: %s %s", request.correlation_id,
                    failure.code(), failure.details())
        return back(REASONS.get(failure.code(), "failed"))
    response = back()
    response.cookies.update(session_reply(session).cookies)
    return response
