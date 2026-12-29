from django.http import JsonResponse
from django.urls import path

from app import auth_views, board, github, messaging, task_page, web


def healthz(request):
    return JsonResponse({"ok": True})


def not_found(request, exception):
    return web.error(404, "no such route")


def server_error(request):
    return web.error(500, "something went wrong")


handler404 = not_found
handler500 = server_error

urlpatterns = [
    path("healthz", healthz),
    path("api/auth/login", auth_views.login),
    path("api/auth/refresh", auth_views.refresh),
    path("api/auth/logout", auth_views.logout),
    path("api/me", auth_views.me),
    path("api/projects", board.projects),
    path("api/projects/<str:project>", board.project),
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
    path("api/channels", messaging.channels),
    path("api/channels/<str:channel>", messaging.channel),
    path("api/channels/<str:channel>/messages", messaging.history),
    path("api/channels/<str:channel>/read", messaging.read),
    path("api/channels/<str:channel>/join", messaging.join),
    path("api/dms", messaging.direct_message),
    path("api/unread", messaging.unread),
    path("api/review/criteria", github.criteria),
    path("webhooks/github", github.webhook),
]
