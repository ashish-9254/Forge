#!/bin/sh
# Generates the Python types from contracts/ into gen/ (git-ignored). Run from services/gateway.
set -eu
contracts=${1:-../../contracts/proto}
rm -rf gen
mkdir gen
python -m grpc_tools.protoc -I "$contracts" --python_out=gen --grpc_python_out=gen \
  $(cd "$contracts" && find . -name '*.proto' | sed 's|^\./||')
