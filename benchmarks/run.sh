#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
go version
printf 'workload: three loopback TLS Stores, %s measured attempts per profile, %s repeat(s)\n' \
  "${ATTEMPTS:-60}" "${REPEATS:-2}"
go test ./store -run '^$' -bench '^BenchmarkThreeStore$' \
  -benchtime="${ATTEMPTS:-60}x" -count="${REPEATS:-2}"
