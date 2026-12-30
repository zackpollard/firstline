#!/usr/bin/env bash
# Writes the number of the next release into every file that names one: version.sh 1.2.3
# Without a number it says which one they have. It works with macOS's bash, sed and perl too.
set -euo pipefail
cd "$(dirname "$0")/../.."
chart=deploy/helm/firstline/Chart.yaml
image=ghcr.io/zackpollard/firstline
old=$(sed -n 's/^appVersion: //p' "$chart")
[[ $old =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "$chart has no version like 1.2.3" >&2; exit 1; }
if [[ $# == 0 ]]; then echo "$old"; exit; fi
[[ $1 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Say a version like 1.2.3" >&2; exit 2; }

export old new=$1 image
# shellcheck disable=SC2016 # those are perl's
git grep -lzF "$image:$old" | xargs -0 perl -pi -e 's/\Q$ENV{image}:$ENV{old}\E(?![0-9.])/$ENV{image}:$ENV{new}/g'
perl -pi -e 's/^(version|appVersion): .*/$1: $ENV{new}/' "$chart"
