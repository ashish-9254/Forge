"""Everything from environment variables. The defaults are for local development only.

The Gateway has no database, so there are no Django apps, sessions or models.
"""

import os


def env(name, default):
    return os.environ.get(name) or default


IDENTITY_ADDR = env("IDENTITY_ADDR", "localhost:9001")
TRACKER_ADDR = env("TRACKER_ADDR", "localhost:9002")
CHAT_ADDR = env("CHAT_ADDR", "localhost:9003")
KEYS_FILE = env("KEYS_FILE", "keys-cache.json")
# Proves to Tracker that a webhook came through the Gateway. Must match Tracker's.
GATEWAY_SECRET = env("GATEWAY_SECRET", "")
# The secret typed into the repository's webhook settings on GitHub.
GITHUB_WEBHOOK_SECRET = env("GITHUB_WEBHOOK_SECRET", "")
# Set to 1 when the site is served over HTTPS.
COOKIE_SECURE = env("COOKIE_SECURE", "0") == "1"

SECRET_KEY = env("SECRET_KEY", "dev-only-not-used-to-sign-anything")
DEBUG = False
ALLOWED_HOSTS = env("ALLOWED_HOSTS", "localhost,127.0.0.1").split(",")
ROOT_URLCONF = "app.urls"
WSGI_APPLICATION = "app.wsgi.application"
MIDDLEWARE = ["app.web.CorrelationMiddleware"]
INSTALLED_APPS = []
DATABASES = {}
USE_TZ = True
APPEND_SLASH = False

LOGGING = {
    "version": 1,
    "disable_existing_loggers": False,
    "formatters": {"plain": {"format": "%(asctime)s %(levelname)s %(name)s %(message)s"}},
    "handlers": {"console": {"class": "logging.StreamHandler", "formatter": "plain"}},
    "root": {"handlers": ["console"], "level": "INFO"},
}

CHANNELI_BASE_URL = os.environ.get("CHANNELI_BASE_URL", "https://channeli.in")
CHANNELI_CLIENT_ID = os.environ.get("CHANNELI_CLIENT_ID", "")
CHANNELI_REDIRECT_URI = os.environ.get(
    "CHANNELI_REDIRECT_URI", "http://localhost:5173/api/auth/channeli/callback")
