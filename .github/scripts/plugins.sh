#!/usr/bin/env bash
# Runs the attacks on the engine for plugins against the binary as it's released, in a container like
# a small installation's: 512 MB, no disk to write to, no capabilities. Then once more on one CPU.
set -euo pipefail
cd "$(dirname "$0")/../.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
chmod 755 "$out"

# Without cgo and without -race, because neither can take the lock. The first line is the Dockerfile's.
export CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o "$out/firstline" ./cmd/firstline
go build -o "$out/attacker" ./internal/plugin/run/testdata/attacker
go test -c -o "$out/run.test" ./internal/plugin/run
go test -c -o "$out/cage.test" ./internal/plugin/cage
go test -c -o "$out/script.test" ./internal/plugin/script

contained() {
  docker run --rm --name "fl-plugins-$$" --user 10001 --read-only --tmpfs /tmp:noexec --cap-drop ALL --security-opt no-new-privileges \
    --network none --memory 512m --memory-swap 512m "$@" --volume "$out:/t:ro" --workdir /t \
    --env FIRSTLINE_TEST_CHILD=/t/firstline --env FIRSTLINE_TEST_ATTACKER=/t/attacker \
    debian:trixie-slim bash -euc '
      # One test at a time, because this memory is for one server and not for two.
      for part in cage script run; do ./$part.test -test.timeout 5m -test.parallel 1; done
      # The kernel ended nobody: every process stayed below its own limit, and all together below that
      # of the container. Kubernetes would have ended the server too.
      echo "at most $(($(cat /sys/fs/cgroup/memory.peak) >> 20)) MB"
      grep "^oom_kill " /sys/fs/cgroup/memory.events | tee /dev/stderr | grep -qx "oom_kill 0"'
}
contained
contained --cpuset-cpus 0
