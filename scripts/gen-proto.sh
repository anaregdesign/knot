#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../pb"
if [[ $(buf --version) != 1.72.0 ]]; then
  echo 'Knot requires Buf 1.72.0' >&2
  exit 1
fi
plugins=$(mktemp -d)
trap 'rm -f "$plugins/protoc-gen-go" "$plugins/protoc-gen-connect-go"; rmdir "$plugins"' EXIT
GOBIN="$plugins" go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
GOBIN="$plugins" go install connectrpc.com/connect/cmd/protoc-gen-connect-go@v1.21.1
buf format --diff --exit-code
buf lint
buf build
PATH="$plugins:$PATH" buf generate
