"""Managing Forge: personal access tokens, accounts, projects, milestones and labels. Identity
and Tracker decide who may do each of these; these views only translate."""

from django.http import HttpResponse, JsonResponse
from google.protobuf import empty_pb2
from google.protobuf.json_format import ParseDict

from app import clients
from app.task_page import message_from
from app.web import body, error, route, to_json
from identity import identity_pb2
from tracker import tracker_pb2


def reply_from(stub, request, method, message, status=200):
    """Calls a service as the signed-in person. An empty answer becomes 204."""
    reply = getattr(stub, method)(
        message,
        metadata=clients.metadata(request.correlation_id, request.caller.token),
        timeout=clients.TIMEOUT,
    )
    if reply.DESCRIPTOR.full_name == "google.protobuf.Empty":
        return HttpResponse(status=204)
    return JsonResponse(to_json(reply), status=status)


def forward(stub, request, method, message_type, status=200, **from_address):
    """Sends the request body, with the fields named by the address on top."""
    message = message_from(request, message_type, **from_address)
    if message is None:
        return error(400, "send a JSON object")
    return reply_from(stub, request, method, message, status)


@route("GET", "POST")
def tokens(request):
    """The caller's own personal access tokens. A new token is shown once, in this reply."""
    if request.method == "GET":
        return reply_from(clients.identity(), request, "ListPersonalAccessTokens",
                          empty_pb2.Empty())
    return forward(clients.identity(), request, "CreatePersonalAccessToken",
                   identity_pb2.CreatePatRequest, 201)


@route("DELETE")
def token(request, token):
    return reply_from(clients.identity(), request, "RevokePersonalAccessToken",
                      identity_pb2.RevokePatRequest(id=token))


@route("PUT")
def roles(request, member):
    """Body: {"roles": ["ROLE_MENTOR"]}, replacing what the member had."""
    # A body without the list would otherwise read as "remove every role".
    if "roles" not in (body(request) or {}):
        return error(400, "roles is required")
    return forward(clients.identity(), request, "SetRoles", identity_pb2.SetRolesRequest,
                   member_id=member)


@route("POST")
def deactivate(request, member):
    return reply_from(clients.identity(), request, "DeactivateMember",
                      identity_pb2.DeactivateMemberRequest(member_id=member))


@route("POST")
def bots(request):
    return forward(clients.identity(), request, "CreateBotMember",
                   identity_pb2.CreateBotMemberRequest, 201)


@route("POST")
def create_project(request):
    return forward(clients.tracker(), request, "CreateProject",
                   tracker_pb2.CreateProjectRequest, 201)


@route("PATCH")
def update_project(request, project):
    return forward(clients.tracker(), request, "UpdateProject",
                   tracker_pb2.UpdateProjectRequest, project=project)


@route("POST")
def project_members(request, project):
    """Body: {"memberId": "...", "role": "PROJECT_ROLE_DEVELOPER"}"""
    return forward(clients.tracker(), request, "AddProjectMember",
                   tracker_pb2.AddProjectMemberRequest, 201, project=project)


@route("DELETE")
def project_member(request, project, member):
    """?role=PROJECT_ROLE_MENTOR removes one role; without it, every role."""
    wanted = request.GET.get("role")
    message = ParseDict({"role": wanted} if wanted else {},
                        tracker_pb2.RemoveProjectMemberRequest())
    message.project = project
    message.member_id = member
    return reply_from(clients.tracker(), request, "RemoveProjectMember", message)


@route("POST")
def milestones(request, project):
    """Body: {"name": "...", "dueDate": {"year": 2027, "month": 1, "day": 5}}"""
    return forward(clients.tracker(), request, "CreateMilestone",
                   tracker_pb2.CreateMilestoneRequest, 201, project=project)


@route("PATCH")
def milestone(request, milestone):
    return forward(clients.tracker(), request, "UpdateMilestone",
                   tracker_pb2.UpdateMilestoneRequest, id=milestone)


@route("POST")
def labels(request, project):
    return forward(clients.tracker(), request, "CreateLabel",
                   tracker_pb2.CreateLabelRequest, 201, project=project)


@route("PATCH", "DELETE")
def label(request, label):
    if request.method == "DELETE":
        return reply_from(clients.tracker(), request, "DeleteLabel",
                          tracker_pb2.DeleteLabelRequest(id=label))
    return forward(clients.tracker(), request, "UpdateLabel",
                   tracker_pb2.UpdateLabelRequest, id=label)
