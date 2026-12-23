#!/usr/bin/env bash
# Runs one part of the Go tests: "store" is a package, "monitor 2/3" every third test of one, and
# "rest" is every package without a job of its own in ci.yml.
set -euo pipefail
cd "$(dirname "$0")/../.."
read -r package part <<<"$1"
module=$(go list -m)

if [[ $package == rest ]]; then
  own=$(yq -r '.jobs.test.strategy.matrix.part[]' .github/workflows/ci.yml | awk -v m="$module" '$1 != "rest" { print m "/internal/" $1 }' | sort -u)
  mapfile -t list < <(go list ./... | grep -vxF "$own")
  # A job for a package that isn't there means that its tests moved.
  [[ $(go list ./... | wc -l) == $((${#list[@]} + $(wc -l <<<"$own"))) ]]
  exec go test -race -timeout 20m "${list[@]}"
fi

if [[ -z $part ]]; then exec go test -race -timeout 20m "./internal/$package"; fi
tests=$(go test -race -list . "./internal/$package" | awk -v n="${part%/*}" -v of="${part#*/}" '/^(Test|Fuzz|Example)/ && ++i % of == n % of' | paste -sd'|')
[[ -n $tests ]]
exec go test -race -timeout 20m -run "^($tests)\$" "./internal/$package"
