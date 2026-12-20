# Managing Firstline from files

Point `firstline apply` or the server's `FIRSTLINE_CONFIG_DIR` at one directory. Firstline reads top-level `.yaml` and `.yml` files in filename order and Markdown files in `runbooks/`. Lists concatenate. Define a settings section once. Earlier rules run first, ahead of console rules. A dry run lists changes and rolls them back. The server checks for file changes every second.

Use unique lowercase slugs, names for sources and monitors, and email addresses for users. Define referenced objects in the files. Enrol any named runner first. In this example the runner is named `edge`. Set `INGEST_TOKEN`, `HEARTBEAT_TOKEN` and `NTFY_TOKEN` in the process environment. Use long random URL-safe values for tokens. Firstline hashes URL tokens and seals channel configuration. Only tokens and channel config expand environment variables. Source config and monitor headers are stored as ordinary JSON, so keep secrets out of them.

## firstline.yaml

```yaml
# Names appear on the status page. Only the public component is listed.
groups:
  - slug: apps
    name: Applications
    position: 1
    collapsed: true
components:
  - slug: photos
    name: Photos
    group: apps
    description: Photo library
    dependsOn: [storage]
    position: 1
    public: true
    alwaysPage: true
  - slug: storage
    name: Storage
    runner: edge
    critical: true

# Post to /ingest/ followed by the value of INGEST_TOKEN.
sources:
  - name: Home
    kind: webhook
    enabled: true
    token: "${INGEST_TOKEN}"
    config: {}
checkRules:
  - source: Home
    matchName: "disk*"
    matchLabels: {site: west}
    component: storage
    graceSeconds: 90
    impact: outage
    muted: false

# The monitor owns its check. A heartbeat uses /hb/ followed by the token.
monitors:
  - name: Front page
    kind: http
    component: photos
    intervalSeconds: 60
    timeoutSeconds: 10
    failuresToFire: 2
    config:
      url: https://photos.example.org/
      method: GET
      expectStatus: ["200-299"]
  - name: Backup
    kind: heartbeat
    intervalSeconds: 86400
    token: "${HEARTBEAT_TOKEN}"
    component: storage
    config: {heartbeatGraceSeconds: 600}
  - name: Storage port
    kind: tcp
    intervalSeconds: 60
    component: storage
    config: {address: "storage.example.org:443"}
  - name: Photos DNS
    kind: dns
    intervalSeconds: 60
    component: photos
    config: {hostname: photos.example.org, recordType: A}

users:
  - email: oncall@example.org
    name: On call
    role: responder
    timezone: Europe/London
    # Sunday is day 0. Omit hours for round-the-clock coverage.
    hours:
      - days: [1, 2, 3, 4, 5]
        start: "09:00"
        end: "17:00"
    channels:
      - name: Phone
        kind: ntfy
        urgentOnly: false
        config:
          server: https://ntfy.example.org
          topic: pages
          token: "${NTFY_TOKEN}"
rotas:
  - slug: weekly
    name: Weekly rota
    members: [oncall@example.org]
    timezone: Europe/London
    startsAt: "2026-12-21T09:00:00Z"
    shiftDays: 7
escalationPolicies:
  - slug: primary
    name: Primary
    isDefault: true
    repeat: 2
    steps:
      - waitMinutes: 5
        targets:
          - rota: weekly
      - waitMinutes: 10
        targets:
          - user: oncall@example.org
policyRules:
  - name: Restart Photos
    tools: [docker_restart]
    classes: [operate]
    runners: [edge]
    components: [photos]
    args: {container: photos}
    effect: ask
    autonomousEffect: allow
    maxPerIncident: 1
    reason: Limit restarts to one per incident

# Omitted fields in these sections use Firstline defaults.
settings:
  statusPage:
    title: Service status
    subscriptions: true
  correlation: {graceSeconds: 60}
  paging: {alwaysSeverity: critical}
  responder: {enabled: false, mode: observe}
  retention: {alertDays: 90}
  publish:
    targets:
      - id: local
        kind: directory
        path: /srv/status
        enabled: true
```

## runbooks/photos.md

```markdown
---
slug: photos-recovery
title: Restore Photos
components: [photos]
checks: ["disk*"]
---
Check free space on the storage host before restarting Photos.
```

A matching console object keeps its ID. Removing an adopted object releases it back to the console with its current values. Removing a file-created user disables the account. Components with incident, maintenance or past status history stay available. Other file-created objects are deleted when omitted. An empty directory requests removal of all managed objects.

For a GitHub publish target, set `repository` to `owner/repo`, optionally set `branch` (default `gh-pages`), and use `secretName` to name a stored access token. For S3 set `bucket`, `endpoint`, `region` and `secretName`. The stored credential is a JSON object with `accessKey`, `secretKey` and optionally `sessionToken`. Both targets accept a `prefix`. Give each target a dedicated location. Reserve `.firstline-manifest.json` for Firstline.
