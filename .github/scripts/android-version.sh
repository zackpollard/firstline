#!/usr/bin/env bash
# Run in the checkout being built. An explicit tag must name this commit.
set -euo pipefail
cd "$(dirname "$0")/../.."
tag=${1:-$(git tag --points-at HEAD --list 'v[0-9]*' '[0-9]*' | head -1)}
name=dev-$(git rev-parse --short HEAD)
if [[ $tag ]]; then
  [[ $tag =~ ^v?[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ && $(git rev-parse --verify --quiet "refs/tags/$tag^{commit}") == "$(git rev-parse HEAD)" ]] ||
    { echo "Expected a version tag on this commit." >&2; exit 1; }
  name=${tag#v}
fi
# Seconds since 2026-01-01 UTC. A shallow checkout gives the same answer.
code=$(( $(git log -1 --format=%ct) - 1767225600 ))
(( code > 0 && code <= 2100000000 )) || { echo "Commit outside Android's version range." >&2; exit 1; }
echo "versionName=$name"
echo "versionCode=$code"
