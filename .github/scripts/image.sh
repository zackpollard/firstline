#!/usr/bin/env bash
# Starts an image that was built here and asks it how it is: image.sh <image>
# No other process of the server's user may read the server's environment, where its secrets can be.
set -euo pipefail
name=fl-image-$$
trap 'docker rm --force "$name" >/dev/null' EXIT
docker run --detach --name "$name" --env FIRSTLINE_TEST=private-value "$1"
for _ in {1..60}; do docker exec "$name" firstline healthcheck && break; sleep 1; done
docker exec "$name" firstline healthcheck
docker exec "$name" bash -ec '
  sees() { tr "\0" "\n" 2>/dev/null < "/proc/$1/environ" | grep -q private-value; }
  sees $$
  for p in /proc/[0-9]*; do
    if [[ $p != /proc/$$ ]] && sees "${p#/proc/}"; then echo "this one: $(tr "\0" " " < "$p/cmdline")"; exit 1; fi
  done'
