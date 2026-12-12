#!/usr/bin/env bash
set -euo pipefail

export LC_ALL=C
version="${1-v0.0.0}"
if [[ ! "$version" =~ ^v0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ || ${#version} -gt 128 ]]; then
  printf 'Not a canonical v0 release tag: %q\n' "$version" >&2
  exit 1
fi

cd "$(dirname "${BASH_SOURCE[0]}")/.."
module=github.com/anaregdesign/knot
tmp=$(mktemp -d "${TMPDIR:-/tmp}/knot-module.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
archive="$tmp/proxy/$module/@v/$version"
mkdir -p "$(dirname "$archive")" "$tmp/consumer"
git show HEAD:go.mod > "$archive.mod"
printf '{"Version":"%s","Time":"%s"}\n' "$version" "$(git show -s --format=%cI HEAD)" > "$archive.info"
git archive --format=zip --prefix="$module@$version/" HEAD > "$archive.zip"

cd "$tmp/consumer"
export GOWORK=off GOFLAGS=-modcacherw GOMODCACHE="$tmp/module-cache" GONOSUMDB="$module" GONOPROXY=none
go mod init example.com/knot-release-check
go mod edit -require "$module@$version"
GOPROXY="file://$tmp/proxy" go mod download "$module@$version"
go build -mod=mod "$module/pb/knot/v1" "$module/pb/knot/v1/knotv1connect" "$module/sdk"
