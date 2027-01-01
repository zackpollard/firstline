#!/usr/bin/env bash
# Renders every deployment file, so a broken one fails CI.
set -euo pipefail
cd "$(dirname "$0")"
scratch=$(mktemp -d); trap 'rm -rf "$scratch"' EXIT
cp -r compose "$scratch/"; mkdir "$scratch/compose/secrets"
touch "$scratch"/compose/secrets/{database_url,secret_key,postgres_password,relay_secret,apple_key.p8}
compose() { docker compose --project-directory "$scratch/compose" "$@" config --quiet; }
export DOCKER_GID=999 FIRSTLINE_RUNNER_URL=https://f.example FIRSTLINE_WATCHDOG_CORE=https://f.example FIRSTLINE_WATCH_TOKEN=x FIRSTLINE_WATCHDOG_NTFY=https://ntfy.example/x FIRSTLINE_PUBLIC_URL=https://f.example
export FIRSTLINE_RELAY_URL=https://push.example FIRSTLINE_RELAY_APP=org.example.firstline FIRSTLINE_RELAY_APPLE_TEAM=x FIRSTLINE_RELAY_APPLE_KEY_ID=x
# Docker quietly makes an empty directory of a mounted file that's missing.
for f in $(grep -ohE '\./[A-Za-z0-9._-]+\.ya?ml' compose/*.yaml); do [ -f "compose/$f" ] || { echo "compose mounts $f, which isn't there" >&2; exit 1; }; done
compose -f "$scratch/compose/compose.yaml"
compose -f "$scratch/compose/compose.yaml" -f "$scratch/compose/postgres.yaml"
compose -f "$scratch/compose/runner.yaml"
compose -f "$scratch/compose/watchdog.yaml"
compose -f "$scratch/compose/relay.yaml"
docker stack config -c swarm/stack.yaml > /dev/null
helm=${HELM:-helm}
chart() { "$helm" template firstline helm/firstline --set publicUrl=https://f.example "$@"; }
"$helm" lint helm/firstline --set publicUrl=https://f.example --quiet
chart > "$scratch/default.yaml"
if grep -q 'kind: ClusterRole' "$scratch/default.yaml"; then exit 1; fi
chart --set runner.enabled=true,runner.tokenSecret=enrol --show-only templates/runner.yaml > "$scratch/runner.yaml"
for want in 'kind: Deployment' 'kind: RoleBinding' 'kind: ClusterRole$' 'pods/log' 'FIRSTLINE_RUNNER_TOKEN' 'claimName: firstline-runner'; do
  grep -q "$want" "$scratch/runner.yaml"
done
if grep -Eq 'secrets|patch|delete|ClusterRoleBinding|nodes' "$scratch/runner.yaml"; then exit 1; fi
chart --set runner.enabled=true,runner.operate=true --set-string 'runner.namespaces[0]=*' --show-only templates/runner.yaml > "$scratch/runner.yaml"
for want in ClusterRoleBinding nodes patch delete kube_rollout_restart kube_delete_pod; do
  grep -q "$want" "$scratch/runner.yaml"
done
if grep -q 'secrets' "$scratch/runner.yaml"; then exit 1; fi
chart --set replicas=3,database.existingSecret=db,secretKey.existingSecret=key,ingress.enabled=true,statusHost=status.example,serviceMonitor.enabled=true,configMap=cfg | grep -q PodDisruptionBudget
chart --set certificates=home-ca --show-only templates/workload.yaml > "$scratch/certificates.yaml"
for want in 'SSL_CERT_DIR, value: "/etc/ssl/certs:/etc/firstline-certificates"' 'mountPath: /etc/firstline-certificates' 'configMap: {name: home-ca}'; do
  grep -qF "$want" "$scratch/certificates.yaml"
done
for bad in "runner.enabled=true,runner.namespaces[0]=../bad" "replicas=2" "database.existingSecret=db" "publicUrl="; do
  if chart --set "$bad" > /dev/null 2>&1; then echo "the chart accepted $bad" >&2; exit 1; fi
done
echo "All deployment files render."
