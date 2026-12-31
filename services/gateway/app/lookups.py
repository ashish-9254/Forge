"""Read-only screens: task search, project activity, agent run logs and who is online. The
services decide what the caller may see."""

from google.protobuf.json_format import ParseDict

from app import clients
from app.messaging import ask, only
from app.web import error, route
from chat import chat_pb2
from tracker import tracker_pb2


@route("GET")
def search(request):
    """?query=map&project=CHK&limit=10, for the Ctrl K box."""
    message = ParseDict(only(request.GET, "query", "project", "limit"),
                        tracker_pb2.SearchTasksRequest())
    return ask(clients.tracker(), request, "SearchTasks", message)


@route("GET")
def activity(request, project):
    """?since=2026-01-01T00:00:00Z&pageSize=50&pageToken=..."""
    message = ParseDict(only(request.GET, "since", "pageSize", "pageToken"),
                        tracker_pb2.ListProjectActivityRequest())
    message.project = project
    return ask(clients.tracker(), request, "ListProjectActivity", message)


@route("GET")
def agent_runs(request):
    """?agent=AGENT_KIND_TRIAGE&task=CHK-1&project=CHK&pageSize=20&pageToken=..."""
    message = ParseDict(only(request.GET, "agent", "task", "project", "pageSize", "pageToken"),
                        tracker_pb2.ListAgentRunsRequest())
    return ask(clients.tracker(), request, "ListAgentRuns", message)


@route("GET")
def agent_run(request, run):
    """One run with its tool calls."""
    return ask(clients.tracker(), request, "GetAgentRun", tracker_pb2.GetAgentRunRequest(id=run))


@route("GET")
def presence(request):
    """?memberId=a&memberId=b, for the dots before the first live update arrives."""
    ids = request.GET.getlist("memberId")
    if not ids or len(ids) > 100:
        return error(400, "give 1 to 100 memberId values")
    return ask(clients.chat(), request, "GetPresence", chat_pb2.GetPresenceRequest(member_ids=ids))
