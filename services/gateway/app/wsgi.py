import os

from django.core.wsgi import get_wsgi_application

os.environ.setdefault("DJANGO_SETTINGS_MODULE", "app.settings")
application = get_wsgi_application()

# Fetch the signing keys now, so that they are saved while Identity is up.
from app import keys  # noqa: E402

keys.shared().load()
