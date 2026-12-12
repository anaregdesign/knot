#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
export KNOT_WORKLOAD_PROFILES="${PROFILES-all}"
export KNOT_WORKLOAD_ATTEMPTS="${ATTEMPTS-40}"
export KNOT_WORKLOAD_SEED="${SEED-42}"
go version
KNOT_RUN_WORKLOADS=1 go test ./store -run '^TestWorkloadScenarios$' -v -count=1 -timeout=5m
