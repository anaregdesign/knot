#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"
models=(QuorumRegister Protocol V0Contracts StoreMachine StoreRefinement StoreRepair StoreExamples)
out=$(mktemp -d)
trap 'for model in "${models[@]}"; do rm -f -- "$out/$model.olean"; done; rmdir -- "$out"' EXIT
export LEAN_PATH="$out"

lean --version
for model in "${models[@]}"; do
  lean -DwarningAsError=true -o "$out/$model.olean" "$model.lean"
done
lean -DwarningAsError=true Verification.lean
