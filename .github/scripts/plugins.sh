#!/usr/bin/env bash
# Runs the attacks on the engine for plugins against the binary as it's released, in a container like
# a small installation's: 512 MB, no disk to write to, no capabilities. Then once more on one CPU.
set -euo pipefail
cd "$(dirname "$0")/../.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
chmod 755 "$out"

# Without cgo and without -race, because neither can take the lock.
export CGO_ENABLED=0
go test -count=1 ./internal/plugin/fit # whole plugins, from their file on
# As in the Dockerfile.
go build -trimpath -ldflags "-s -w" -o "$out/firstline" ./cmd/firstline
go build -o "$out/attacker" ./internal/plugin/run/testdata/attacker
for part in run cage script module; do go test -c -o "$out/$part.test" "./internal/plugin/$part"; done
# Modules, as an author would build them. AWS's own library is in one, because that's as large as they get.
for module in hostile aws; do
  GOOS=wasip1 GOARCH=wasm go build -C internal/plugin/run/testdata/modules -buildmode=c-shared -trimpath -ldflags "-s -w" -o "$out/$module.wasm" "./$module"
done
chmod 644 "$out"/*.wasm

contained() {
  docker run --rm --name "fl-plugins-$$" --user 10001 --read-only --tmpfs /tmp:noexec --cap-drop ALL --security-opt no-new-privileges \
    --network none --memory 512m --memory-swap 512m "$@" --volume "$out:/t:ro" --workdir /t \
    --env FIRSTLINE_TEST_CHILD=/t/firstline --env FIRSTLINE_TEST_ATTACKER=/t/attacker \
    --env FIRSTLINE_TEST_MODULE=/t/hostile.wasm --env FIRSTLINE_TEST_AWS=/t/aws.wasm \
    debian:trixie-slim bash -euc '
      # What compiling takes on this processor is a number that somebody may want to look up.
      ./run.test -test.v -test.run "^TestAWSLibrary$"
      # One test at a time, because this memory is for one server and not for two.
      for part in cage script module run; do ./$part.test -test.timeout 10m -test.parallel 1; done
      # The kernel ended nobody: every process stayed below its own limit, and all together below that
      # of the container. Kubernetes would have ended the server too.
      echo "at most $(($(cat /sys/fs/cgroup/memory.peak) >> 20)) MB"
      grep "^oom_kill " /sys/fs/cgroup/memory.events | tee /dev/stderr | grep -qx "oom_kill 0"'
}
contained
contained --cpuset-cpus 0
