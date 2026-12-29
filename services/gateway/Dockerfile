# Gateway (Django). Build from the repo root, because the Python types are generated from
# contracts/: docker compose build gateway

FROM python:3.12-slim-trixie
WORKDIR /srv/gateway
COPY services/gateway/requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt
COPY contracts/proto /tmp/proto
COPY services/gateway/genproto.sh ./
COPY services/gateway/app ./app
RUN sh genproto.sh /tmp/proto
RUN useradd --system --uid 10001 forge && mkdir /data && chown forge /data
USER forge
ENV KEYS_FILE=/data/keys-cache.json PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
EXPOSE 8080
# No --preload: each worker must open its own gRPC connections.
CMD ["gunicorn", "--bind", "0.0.0.0:8080", "--workers", "2", "--threads", "8", "--access-logfile", "-", "app.wsgi:application"]
