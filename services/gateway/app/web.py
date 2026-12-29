"""What every route shares: the correlation id, JSON bodies and errors, and sign-in."""

import json
import logging
import re
import uuid
from functools import wraps

import grpc
from django.http import JsonResponse
from django.views.decorators.http import require_http_methods
from google.protobuf.json_format import MessageToDict, ParseError

from app import keys

log = logging.getLogger(__name__)

# A caller-supplied id ends up in logs, so only a safe shape is accepted.
SAFE_ID = re.compile(r"[A-Za-z0-9._-]{1,100}")

HTTP_STATUS = {
    grpc.StatusCode.INVALID_ARGUMENT: 400,
    grpc.StatusCode.UNAUTHENTICATED: 401,
    grpc.StatusCode.PERMISSION_DENIED: 403,
    grpc.StatusCode.NOT_FOUND: 404,
    grpc.StatusCode.ALREADY_EXISTS: 409,
    grpc.StatusCode.FAILED_PRECONDITION: 409,
    grpc.StatusCode.RESOURCE_EXHAUSTED: 429,
    grpc.StatusCode.UNIMPLEMENTED: 501,
    grpc.StatusCode.UNAVAILABLE: 503,
    grpc.StatusCode.DEADLINE_EXCEEDED: 503,
}


class CorrelationMiddleware:
    def __init__(self, get_response):
        self.get_response = get_response

    def __call__(self, request):
        given = request.headers.get("X-Correlation-Id", "")
        request.correlation_id = given if SAFE_ID.fullmatch(given) else str(uuid.uuid4())
        response = self.get_response(request)
        response["X-Correlation-Id"] = request.correlation_id
        response["Cache-Control"] = "no-store"
        return response


def error(status, message):
    return JsonResponse({"error": message}, status=status)


def to_json(message):
    """The same protobuf JSON form that Chat uses."""
    return MessageToDict(message, always_print_fields_with_no_presence=True)


def body(request):
    """The JSON object sent with a request, or None."""
    try:
        data = json.loads(request.body)
    except ValueError:
        return None
    return data if isinstance(data, dict) else None


def route(*methods, signed_in=True):
    """Wraps a view: allowed methods, sign-in and error replies."""

    def wrap(view):
        @require_http_methods(methods)
        @wraps(view)
        def inner(request, *args, **kwargs):
            # A page on another site cannot send this content type without being allowed to.
            if request.method != "GET" and request.content_type != "application/json":
                return error(415, "send application/json")
            try:
                if signed_in:
                    scheme, _, token = request.headers.get("Authorization", "").partition(" ")
                    if scheme.lower() != "bearer" or not token:
                        return error(401, "sign in first")
                    request.caller = keys.shared().verify(token.strip())
                return view(request, *args, **kwargs)
            except keys.InvalidToken:
                return error(401, "invalid or expired token")
            except ParseError as problem:
                return error(400, str(problem))
            except keys.CannotVerify:
                return error(503, "cannot verify tokens right now")
            except grpc.RpcError as failure:
                status = HTTP_STATUS.get(failure.code(), 500)
                if status < 500:
                    return error(status, failure.details())
                # The cause goes to the log; the caller gets generic text.
                log.error("%s %s: %s %s", request.correlation_id, request.path,
                          failure.code(), failure.details())
                return error(status, "a service is unavailable" if status == 503
                             else "something went wrong")

        return inner

    return wrap
