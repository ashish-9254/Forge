#!/bin/sh
# Generates the gRPC stubs from the shared contracts into gen/ (git-ignored).
set -e
cd "$(dirname "$0")"
rm -rf gen && mkdir gen
python -m grpc_tools.protoc -I ../../contracts/proto --python_out=gen --grpc_python_out=gen \
  common/date.proto identity/member.proto identity/identity.proto tracker/tracker.proto events/events.proto chat/chat.proto
