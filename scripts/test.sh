#!/usr/bin/env bash
# vet, format check and tests (with the race detector). Extra arguments go to go test.
set -Eeuo pipefail
cd "$(dirname "$0")/.."
if command -v mise >/dev/null 2>&1 && gobin=$(mise where go@1.26 2>/dev/null); then
  export PATH="$gobin/bin:$PATH"
fi
export GOTOOLCHAIN=local
bad=$(gofmt -l cmd internal)
[ -z "$bad" ] || { echo "gofmt needed:" "$bad" >&2; exit 1; }
go vet ./...
go test -race -count=1 "$@" ./...
