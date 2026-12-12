#!/usr/bin/env bash
set -euo pipefail

export LC_ALL=C
version="${1-v0.0.0}"
if [[ ! "$version" =~ ^v0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ || ${#version} -gt 128 ]]; then
  printf 'Not a canonical v0 release tag: %q\n' "$version" >&2
  exit 1
fi

cd "$(dirname "${BASH_SOURCE[0]}")/.."
namespace=github.com/anaregdesign/knot
tmp=$(mktemp -d "${TMPDIR:-/tmp}/knot-module.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
export GOWORK=off GOFLAGS=-modcacherw GOMODCACHE="$tmp/module-cache" GONOSUMDB="$namespace/*"
revision=$(git rev-parse HEAD)
timestamp=$(git show -s --format=%cI "$revision")
for part in pb sdk store; do
  module="$namespace/$part"
  archive="$tmp/proxy/$module/@v/$version"
  consumer="$tmp/consumer/$part"
  mkdir -p "$(dirname "$archive")" "$consumer"
  git show "$revision:$part/go.mod" > "$archive.mod"
  printf '{"Version":"%s","Time":"%s"}\n' "$version" "$timestamp" > "$archive.info"
  git archive --format=zip --prefix="$module@$version/" "$revision:$part" > "$archive.zip"

  go -C "$consumer" mod init "example.com/knot-release-check/$part"
  go -C "$consumer" mod edit -require "$module@$version"
  GOPROXY="file://$tmp/proxy" GONOPROXY=none go -C "$consumer" mod download "$module@$version"
  case "$part" in
    pb) targets=("$module/...") ;;
    sdk) targets=("$module") ;;
    store) targets=("$module/cmd/knot-store") ;;
  esac
  # Only the named candidate came from the local proxy. Resolve pinned siblings from Git.
  GONOPROXY="$namespace/*" go -C "$consumer" build -mod=mod "${targets[@]}"
  printf 'Built %s@%s from %s (local preview)\n' "$module" "$version" "$revision"
done
