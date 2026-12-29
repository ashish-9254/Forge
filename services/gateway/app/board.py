"""Projects and tasks: what the sidebar, board and My Tasks need. Tracker decides who may
see or change anything; these views only translate."""

from datetime import date

import grpc
from django.http import JsonResponse
from google.protobuf.json_format import ParseDict

from app import clients
from app.web import body, error, route, to_json
from chat import chat_pb2
from tracker import tracker_pb2

# Query parameter to request field. The first group may be repeated.
LISTS = {"state": "states", "priority": "priorities", "label": "labelIds"}
SINGLE = ("project", "assigneeId", "reviewerId", "milestoneId", "pageSize", "pageToken")


def call(request, method, message):
    """Calls Tracker as the signed-in person."""
    return getattr(clients.tracker(), method)(
        message,
        metadata=clients.metadata(request.correlation_id, request.caller.token),
        timeout=clients.TIMEOUT,
    )


@route("GET")
def projects(request):
    wanted = request.GET.get("status")
    message = ParseDict({"status": wanted} if wanted else {}, tracker_pb2.ListProjectsRequest())
    return JsonResponse(to_json(call(request, "ListProjects", message)))


@route("GET")
def project(request, project):
    """Everything a project screen needs, in one reply."""
    found = call(request, "GetProject", tracker_pb2.GetProjectRequest(project=project))
    members = call(request, "ListProjectMembers",
                   tracker_pb2.ListProjectMembersRequest(project=project))
    milestones = call(request, "ListMilestones",
                      tracker_pb2.ListMilestonesRequest(project=project))
    labels = call(request, "ListLabels", tracker_pb2.ListLabelsRequest(project=project))
    return JsonResponse({
        "project": to_json(found),
        **to_json(members),
        **to_json(milestones),
        **to_json(labels),
    })


def task_filter(query):
    """The query string as ListTasksRequest fields, or None if it makes no sense."""
    fields = {}
    for name in query:
        if name in LISTS:
            fields[LISTS[name]] = query.getlist(name)
        elif name in SINGLE:
            fields[name] = query[name]
        elif name == "mine":
            fields["assignedToMe"] = query[name] == "true"
        elif name == "dueBefore":
            try:
                day = date.fromisoformat(query[name])
            except ValueError:
                return None
            fields[name] = {"year": day.year, "month": day.month, "day": day.day}
        else:
            return None
    return fields


@route("GET", "POST")
def tasks(request):
    if request.method == "POST":
        data = body(request)
        if data is None:
            return error(400, "send a JSON object")
        created = call(request, "CreateTask", ParseDict(data, tracker_pb2.CreateTaskRequest()))
        return JsonResponse(to_json(created), status=201)

    fields = task_filter(request.GET)
    if fields is None:
        return error(400, "unknown or badly formed filter")
    message = ParseDict(fields, tracker_pb2.ListTasksRequest())
    return JsonResponse(to_json(call(request, "ListTasks", message)))


def online(request, member_id):
    """Whether someone is online, or None if Chat cannot say. The page works either way."""
    try:
        reply = clients.chat().GetPresence(
            chat_pb2.GetPresenceRequest(member_ids=[member_id]),
            metadata=clients.metadata(request.correlation_id, request.caller.token),
            timeout=1,
        )
    except grpc.RpcError:
        return None
    return any(p.status == chat_pb2.PRESENCE_STATUS_ONLINE for p in reply.presence)


@route("GET", "PATCH")
def task(request, task):
    if request.method == "PATCH":
        data = body(request)
        if data is None:
            return error(400, "send a JSON object")
        message = ParseDict(data, tracker_pb2.UpdateTaskRequest())
        message.task = task  # the address decides which task, never the body
        return JsonResponse(to_json(call(request, "UpdateTask", message)))
    found = call(request, "GetTask", tracker_pb2.GetTaskRequest(task=task))
    reply = to_json(found)
    assignee = found.summary.assignee.id
    reply["assigneeOnline"] = online(request, assignee) if assignee else None
    return JsonResponse(reply)


@route("POST")
def handoff(request, task):
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    message = ParseDict(data, tracker_pb2.HandoffRequest())
    message.task = task
    return JsonResponse(to_json(call(request, "Handoff", message)))
