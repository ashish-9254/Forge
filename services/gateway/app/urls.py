from django.http import JsonResponse
from django.urls import path

from app import auth_views, web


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
]
