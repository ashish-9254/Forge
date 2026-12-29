"""The two routes GitHub calls: webhooks, and the review job asking what a task must do."""

import hashlib
import hmac

from django.conf import settings
from django.http import HttpResponse, JsonResponse

from app import clients
from app.web import error, route, to_json
from identity import identity_pb2
from tracker import tracker_pb2


def signed_by_github(payload, signature):
    """Whether X-Hub-Signature-256 matches the body. With no secret set, nothing does."""
    secret = settings.GITHUB_WEBHOOK_SECRET
    if not secret:
        return False
    expected = "sha256=" + hmac.new(secret.encode(), payload, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected.encode(), signature.encode())


@route("POST", signed_in=False)
def webhook(request):
    if not signed_by_github(request.body, request.headers.get("X-Hub-Signature-256", "")):
        return error(401, "bad signature")
    delivery = request.headers.get("X-GitHub-Delivery", "")
    event = request.headers.get("X-GitHub-Event", "")
    if not delivery or not event:
        return error(400, "missing GitHub headers")
    # The body goes on unchanged: Tracker reads what it needs from it.
    clients.tracker().RecordGithubEvent(
        tracker_pb2.RecordGithubEventRequest(
            delivery_id=delivery, event_name=event, payload=request.body),
        metadata=clients.metadata(request.correlation_id)
        + [("x-gateway-secret", settings.GATEWAY_SECRET)],
        timeout=clients.TIMEOUT,
    )
    return HttpResponse(status=204)


@route("GET", signed_in=False)
def criteria(request):
    """?task=CHK-1&repo=owner/name, with the review bot's personal access token."""
    scheme, _, pat = request.headers.get("Authorization", "").partition(" ")
    if scheme.lower() != "bearer" or not pat.strip():
        return error(401, "send a personal access token")
    # Identity swaps the long-lived token for a short-lived one that Tracker can verify.
    claims = clients.identity().ValidatePersonalAccessToken(
        identity_pb2.ValidatePatRequest(token=pat.strip()),
        metadata=clients.metadata(request.correlation_id),
        timeout=clients.TIMEOUT,
    )
    found = clients.tracker().GetAcceptanceCriteria(
        tracker_pb2.GetAcceptanceCriteriaRequest(
            task=request.GET.get("task", ""), github_repo=request.GET.get("repo", "")),
        metadata=clients.metadata(request.correlation_id, claims.access_token),
        timeout=clients.TIMEOUT,
    )
    return JsonResponse(to_json(found))
