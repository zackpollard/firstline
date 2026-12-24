#!/usr/bin/env bash
# Runs one part of the Go tests: "store" is a package, "monitor 2/3" every third test of one, and
# "rest" is every package without a job of its own in ci.yml.
set -euo pipefail
cd "$(dirname "$0")/../.."
read -r package part <<<"$1"
module=$(go list -m)

# The race detector itself can crash in tests with a synctest bubble, which Go 1.27 should fix
# (golang/go#76691, golang/go#78156). Then they run once more. A test that fails is never repeated.
race() {
  local out code=0
  out=$(mktemp)
  go test -race -timeout 20m "$@" 2>&1 | tee "$out" || code=$?
  if [[ $code != 0 ]] && grep -q '^ThreadSanitizer: CHECK failed' "$out" && ! grep -q '^ *--- FAIL' "$out"; then
    echo "::warning::The race detector crashed, so these tests run once more"
    code=0
    go test -race -timeout 20m "$@" || code=$?
  fi
  exit $code
}

if [[ $package == rest ]]; then
  own=$(yq -r '.jobs.test.strategy.matrix.part[]' .github/workflows/ci.yml | awk -v m="$module" '$1 != "rest" { print m "/internal/" $1 }' | sort -u)
  mapfile -t list < <(go list ./... | grep -vxF "$own")
  # A job for a package that isn't there means that its tests moved.
  [[ $(go list ./... | wc -l) == $((${#list[@]} + $(wc -l <<<"$own"))) ]]
  race "${list[@]}"
fi

if [[ -z $part ]]; then race "./internal/$package"; fi
tests=$(go test -race -list . "./internal/$package" | awk -v n="${part%/*}" -v of="${part#*/}" '/^(Test|Fuzz|Example)/ && ++i % of == n % of' | paste -sd'|')
[[ -n $tests ]]
race -run "^($tests)\$" "./internal/$package"
