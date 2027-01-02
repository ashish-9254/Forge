from django.http import JsonResponse
from django.urls import path

from app import auth_views, board, channeli, github, lookups, management, messaging, task_page, web


def healthz(request):
    return JsonResponse({"ok": True})


def not_found(request, exception):
    return web.error(404, "no such route")


def server_error(request):
    return web.error(500, "something went wrong")


def by_method(default, **others):
    """One address served by different views. Any other method gets the default's 405."""

    def view(request, *args, **kwargs):
        return others.get(request.method, default)(request, *args, **kwargs)

    return view


handler404 = not_found
handler500 = server_error

urlpatterns = [
    path("healthz", healthz),
    path("api/auth/login", auth_views.login),
    path("api/auth/refresh", auth_views.refresh),
    path("api/auth/logout", auth_views.logout),
    path("api/auth/channeli", channeli.start),
    path("api/auth/channeli/callback", channeli.callback),
    path("api/auth/register", auth_views.register),
    path("api/auth/verify-otp", auth_views.verify_otp),
    path("api/auth/add-email", auth_views.add_email),
    path("api/me", auth_views.me),
    path("api/projects", by_method(board.projects, POST=management.create_project)),
    path("api/projects/<str:project>",
         by_method(board.project, PATCH=management.update_project)),
    path("api/projects/<str:project>/members", management.project_members),
    path("api/projects/<str:project>/members/<str:member>", management.project_member),
    path("api/projects/<str:project>/milestones", management.milestones),
    path("api/milestones/<str:milestone>", management.milestone),
    path("api/projects/<str:project>/labels", management.labels),
    path("api/labels/<str:label>", management.label),
    path("api/tasks", board.tasks),
    path("api/tasks/<str:task>", board.task),
    path("api/tasks/<str:task>/handoff", board.handoff),
    path("api/tasks/<str:task>/comments", task_page.comments),
    path("api/tasks/<str:task>/timeline", task_page.timeline),
    path("api/tasks/<str:task>/submit-review", task_page.submit_review),
    path("api/tasks/<str:task>/re-review", task_page.re_review),
    path("api/tasks/<str:task>/approve", task_page.approve),
    path("api/tasks/<str:task>/subtasks", task_page.subtasks),
    path("api/tasks/<str:task>/blockers", task_page.blockers),
    path("api/tasks/<str:task>/blockers/<str:blocker>", task_page.blocker),
    path("api/comments/<str:comment>", task_page.comment),
    path("api/subtasks/<str:subtask>", task_page.subtask),
    path("api/members", messaging.members),
    path("api/members/<str:member>/roles", management.roles),
    path("api/members/<str:member>/deactivate", management.deactivate),
    path("api/bots", management.bots),
    path("api/tokens", management.tokens),
    path("api/tokens/<str:token>", management.token),
    path("api/channels", messaging.channels),
    path("api/channels/<str:channel>", messaging.channel),
    path("api/channels/<str:channel>/messages", messaging.history),
    path("api/channels/<str:channel>/read", messaging.read),
    path("api/channels/<str:channel>/join", messaging.join),
    path("api/dms", messaging.direct_message),
    path("api/unread", messaging.unread),
    path("api/search", lookups.search),
    path("api/projects/<str:project>/activity", lookups.activity),
    path("api/agent-runs", lookups.agent_runs),
    path("api/agent-runs/<str:run>", lookups.agent_run),
    path("api/presence", lookups.presence),
    path("api/review/criteria", github.criteria),
    path("webhooks/github", github.webhook),
]
