#!/usr/bin/env bash
# Fails when the engine that runs plugins has a security advisory and our version might not have the
# fix. An advisory names the version that has it, and GitHub knows whether our commit came after that
# one. Whatever can't be read counts as not fixed, so somebody looks at it.
set -euo pipefail
engine=github.com/dop251/goja
api=${GITHUB_API_URL:-https://api.github.com}/repos/${engine#*/}

# Advisories that somebody has looked at and that need no fix here, as "GHSA-… why". Without a line
# here one that names no version would fail every day.
seen=()

ask() {
  local login=()
  [[ -z ${GITHUB_TOKEN:-} ]] || login=(--header "Authorization: Bearer $GITHUB_TOKEN")
  curl --silent --show-error --fail --location --retry 5 --header "Accept: application/vnd.github+json" "${login[@]}" "$api/$1"
}

# commit takes the commit out of a version that Go made of one. Any other version is a tag.
commit() { sed -E 's/^v[0-9.]+-([0-9a-z.]+\.)?[0-9]{14}-([0-9a-f]{12})$/\2/' <<<"$1"; }

version=$(awk -v m="$engine" '$1 == m || $1 == "require" && $2 == m { print $(NF == 2 ? 2 : 3); exit }' "${1:-go.mod}")
[[ -n $version ]] || { echo "::error::go.mod doesn't have $engine"; exit 1; }
ours=$(commit "$version")

list=$(ask "security-advisories?state=published&per_page=100" | jq -e 'if type == "array" and length < 100 then . else empty end') ||
  { echo "::error::GitHub didn't say which advisories there are"; exit 1; }
# One line for each: its ID, and the version that has the fix for each thing that it's about.
rows=$(jq -r '.[] | select(.withdrawn_at == null) | [.ghsa_id, ((.vulnerabilities // [{}])[] | .patched_versions // "" | gsub("[,\\s]+"; " ") | if . == "" then "none" else . end)] | join(" ")' <<<"$list")
bad=0
while read -r id fixes; do
  if [[ -z $id ]] || grep -q "^$id " <(printf '%s\n' "${seen[@]}"); then continue; fi
  fixed=yes
  for fix in ${fixes:-none}; do
    [[ $fix =~ ^v[0-9][0-9A-Za-z.-]*$ ]] && behind=$(ask "compare/$(commit "$fix")...$ours?per_page=1" | jq .behind_by) && [[ $behind == 0 ]] || fixed=no
  done
  if [[ $fixed == yes ]]; then
    echo "$id: $version has the fix"
  else
    bad=1
    echo "::error::$version might not have the fix for https://github.com/${engine#*/}/security/advisories/$id. Update it, or write into .github/scripts/advisories.sh why it needs none."
  fi
done <<<"$rows"
exit $bad
