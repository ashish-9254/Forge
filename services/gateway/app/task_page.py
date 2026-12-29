"""The task page: comments, timeline, checklist, blockers and review. Tracker decides who may
do each of these, and leaves internal entries out for people who may not see them."""

from django.http import HttpResponse, JsonResponse
from google.protobuf.json_format import ParseDict

from app.board import call
from app.web import body, error, route, to_json
from tracker import tracker_pb2


def message_from(request, message_type, **from_address):
    """The request message from the body, with the fields named by the address on top, or
    None if the body is not a JSON object. No body at all counts as an empty one."""
    data = body(request) if request.body else {}
    if data is None:
        return None
    message = ParseDict(data, message_type())
    for field, value in from_address.items():
        setattr(message, field, value)
    return message


def forward(request, method, message_type, status=200, **from_address):
    message = message_from(request, message_type, **from_address)
    if message is None:
        return error(400, "send a JSON object")
    reply = call(request, method, message)
    if reply.DESCRIPTOR.full_name == "google.protobuf.Empty":
        return HttpResponse(status=204)
    return JsonResponse(to_json(reply), status=status)


def page(request, method, message_type, task):
    """One page of a task's comments or timeline."""
    fields = {k: v for k, v in request.GET.items() if k in ("pageSize", "pageToken")}
    message = ParseDict(fields, message_type())
    message.task = task
    return JsonResponse(to_json(call(request, method, message)))


@route("GET", "POST")
def comments(request, task):
    if request.method == "GET":
        return page(request, "ListComments", tracker_pb2.ListCommentsRequest, task)
    return forward(request, "AddComment", tracker_pb2.AddCommentRequest, 201, task=task)


@route("PATCH", "DELETE")
def comment(request, comment):
    if request.method == "DELETE":
        return forward(request, "DeleteComment", tracker_pb2.DeleteCommentRequest, id=comment)
    return forward(request, "EditComment", tracker_pb2.EditCommentRequest, id=comment)


@route("GET")
def timeline(request, task):
    return page(request, "ListTimeline", tracker_pb2.ListTimelineRequest, task)


@route("POST")
def submit_review(request, task):
    return forward(request, "SubmitForReview", tracker_pb2.SubmitForReviewRequest, task=task)


@route("POST")
def re_review(request, task):
    return forward(request, "RequestReReview", tracker_pb2.RequestReReviewRequest, task=task)


@route("POST")
def approve(request, task):
    return forward(request, "ApproveTask", tracker_pb2.ApproveTaskRequest, task=task)


@route("POST")
def subtasks(request, task):
    return forward(request, "AddSubtask", tracker_pb2.AddSubtaskRequest, 201, task=task)


@route("PATCH", "DELETE")
def subtask(request, subtask):
    if request.method == "DELETE":
        return forward(request, "DeleteSubtask", tracker_pb2.DeleteSubtaskRequest, id=subtask)
    return forward(request, "UpdateSubtask", tracker_pb2.UpdateSubtaskRequest, id=subtask)


@route("POST")
def blockers(request, task):
    """Body: {"blocker": "CHK-1"}, the task that must finish before this one."""
    return forward(request, "AddDependency", tracker_pb2.DependencyRequest, blocked=task)


@route("DELETE")
def blocker(request, task, blocker):
    return forward(request, "RemoveDependency", tracker_pb2.DependencyRequest,
                   blocked=task, blocker=blocker)
