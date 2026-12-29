"""Channels and history for the chat panel, and the member search behind @mentions and new
direct messages. Live messages do not come here: the browser talks to Chat's WebSocket."""

from django.http import JsonResponse
from google.protobuf import empty_pb2
from google.protobuf.json_format import ParseDict

from app import clients
from app.web import body, error, route, to_json
from chat import chat_pb2
from identity import identity_pb2


def ask(stub, request, method, message):
    """Calls a service as the signed-in person and replies with what it said."""
    reply = getattr(stub, method)(
        message,
        metadata=clients.metadata(request.correlation_id, request.caller.token),
        timeout=clients.TIMEOUT,
    )
    return JsonResponse(to_json(reply))


def only(query, *names):
    """The named query parameters that were given."""
    return {name: query[name] for name in names if query.get(name)}


@route("GET")
def members(request):
    """?query=am&role=ROLE_DEVELOPER&limit=10"""
    message = ParseDict(only(request.GET, "query", "role", "limit"),
                        identity_pb2.SearchMembersRequest())
    return ask(clients.identity(), request, "SearchMembers", message)


@route("GET")
def channels(request):
    """?kind=CHANNEL_KIND_DM&projectId=...&taskId=...; a taskId finds that task's thread."""
    task_id = request.GET.get("taskId")
    if task_id:
        message = chat_pb2.GetChannelRequest(task_id=task_id)
        return ask(clients.chat(), request, "GetChannel", message)
    message = ParseDict(only(request.GET, "kind", "projectId"), chat_pb2.ListChannelsRequest())
    return ask(clients.chat(), request, "ListChannels", message)


@route("GET")
def channel(request, channel):
    message = chat_pb2.GetChannelRequest(channel_id=channel)
    return ask(clients.chat(), request, "GetChannel", message)


@route("GET")
def history(request, channel):
    """?beforeSeq=40&limit=50 pages backwards."""
    message = ParseDict(only(request.GET, "beforeSeq", "limit"), chat_pb2.ListMessagesRequest())
    message.channel_id = channel
    return ask(clients.chat(), request, "ListMessages", message)


@route("POST")
def read(request, channel):
    """Body: {"seq": 12}"""
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    message = ParseDict(data, chat_pb2.MarkReadRequest())
    message.channel_id = channel
    return ask(clients.chat(), request, "MarkRead", message)


@route("POST")
def join(request, channel):
    message = chat_pb2.JoinChannelRequest(channel_id=channel)
    return ask(clients.chat(), request, "JoinChannel", message)


@route("POST")
def direct_message(request):
    """Body: {"memberId": "..."}"""
    data = body(request)
    if data is None:
        return error(400, "send a JSON object")
    message = ParseDict(data, chat_pb2.OpenDirectMessageRequest())
    return ask(clients.chat(), request, "OpenDirectMessage", message)


@route("GET")
def unread(request):
    return ask(clients.chat(), request, "GetUnreadCounts", empty_pb2.Empty())
