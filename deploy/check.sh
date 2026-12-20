#!/usr/bin/env bash
# Renders every deployment file, so a broken one fails CI.
set -euo pipefail
cd "$(dirname "$0")"
scratch=$(mktemp -d); trap 'rm -rf "$scratch"' EXIT
cp -r compose "$scratch/"; mkdir "$scratch/compose/secrets"
touch "$scratch"/compose/secrets/{database_url,secret_key,postgres_password}
compose() { docker compose --project-directory "$scratch/compose" "$@" config --quiet; }
export DOCKER_GID=999 FIRSTLINE_RUNNER_URL=https://f.example FIRSTLINE_WATCHDOG_URL=https://f.example FIRSTLINE_WATCHDOG_TOKEN=x FIRSTLINE_PUBLIC_URL=https://f.example
compose -f "$scratch/compose/compose.yaml"
compose -f "$scratch/compose/compose.yaml" -f "$scratch/compose/postgres.yaml"
compose -f "$scratch/compose/runner.yaml"
compose -f "$scratch/compose/watchdog.yaml"
docker stack config -c swarm/stack.yaml > /dev/null
helm=${HELM:-helm}
chart() { "$helm" template firstline helm/firstline --set publicUrl=https://f.example "$@"; }
"$helm" lint helm/firstline --set publicUrl=https://f.example --quiet
chart > /dev/null
chart --set replicas=3,database.existingSecret=db,secretKey.existingSecret=key,ingress.enabled=true,statusHost=status.example,serviceMonitor.enabled=true,configMap=cfg | grep -q PodDisruptionBudget
for bad in "replicas=2" "database.existingSecret=db" "publicUrl="; do
  if chart --set "$bad" > /dev/null 2>&1; then echo "the chart accepted $bad" >&2; exit 1; fi
done
echo "All deployment files render."
