# Managing Firstline from files

Point `firstline apply` or the server's `FIRSTLINE_CONFIG_DIR` at one directory. Firstline reads top-level `.yaml` and `.yml` files in filename order and Markdown files in `runbooks/`. Lists concatenate. Define a settings section once. Earlier rules run first, ahead of console rules. Run `firstline apply --dry-run --dir ./config` to preview changes in `./config` and roll them back. A dry run doesn't try the login of a secret store. Press **Test login** in the console for that, once the files are applied. A dry run never migrates the database. If the schema is behind or ahead, use the same version as the running server. The server looks at the files every second and applies a change once they've stayed the same for a second. Every 30 seconds it also checks for changes made directly in the database. If it can't use the files, it logs the problem once, shows it to admins in the overview and changes nothing.

Use unique lowercase slugs, names for sources and monitors, and email addresses for users. Define referenced objects in the files. Enrol any named runner first. In this example the runner is named `edge`. Set `INGEST_TOKEN`, `HEARTBEAT_TOKEN`, `HEARTBEAT_PING_KEY`, `DEPLOY_READ_TOKEN` and `NTFY_TOKEN` in the process environment. Use long random URL-safe values for tokens, and a different one for each source and heartbeat. Firstline hashes URL tokens and seals channel configuration. Only tokens, the ping key, channel config, the GitHub App private key, store logins and repository credentials expand environment variables. Source config and monitor headers are stored as ordinary JSON, so keep secrets out of them.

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
    escalationPolicy: primary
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

# The monitor owns its check. A heartbeat's address is /hb/ followed by its token.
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
      certWarnDays: 21
  - name: Backup
    kind: heartbeat
    token: "${HEARTBEAT_TOKEN}"
    component: storage
    config: {schedule: "30 2 * * *", timezone: Europe/London, heartbeatGraceSeconds: 1800}
  - name: Certificate renewal
    kind: heartbeat
    intervalSeconds: 604800
    slug: certificate-renewal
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
  - name: Printer
    kind: ping
    intervalSeconds: 300
    runner: edge
    muted: true
    config: {hostname: printer.lan}
# Opens every heartbeat with a slug, at /ping/ followed by the key and the slug.
pingKey: "${HEARTBEAT_PING_KEY}"

repositories:
  - name: deploy
    url: https://git.example.invalid/team/deploy.git
    branch: main
    description: Service settings are under apps/, one folder per service.
    credential:
      username: git
      token: "${DEPLOY_READ_TOKEN}"
    hidden: ["private", "apps/*/secrets.yaml"]

users:
  - email: oncall@example.org
    name: On call
    role: responder
    timezone: Europe/London
    # Sunday is day 0. Set hours to [] for round-the-clock coverage.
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
    neverSay: [Private Product]
  correlation: {graceSeconds: 60}
  paging: {alwaysSeverity: critical}
  responder: {enabled: false, mode: observe, web: true}  # Set web to false to disable public pages and searches.
  retention: {alertDays: 90}
  publish:
    targets:
      - id: local
        kind: directory
        path: /srv/status
        enabled: true
```

## Monitors

[Monitoring](monitoring.md) says what each kind does. The console writes any monitor, or all of them, as text for these files: choose **Show as a config file** in its menu. Loading that text changes nothing, so you can start in the console and move to files later.

- Only heartbeats have a `slug` or a `token`, and each needs one of the two. A heartbeat from Healthchecks can keep its address: its `token` is the UUID at the end of it.
- With `schedule`, leave out `intervalSeconds`. The `timezone` is UTC and the grace an hour unless you say otherwise.
- `runner` is the name of an enrolled runner. Its own file [has to allow it](runners.md#monitors).
- `muted: true` keeps a monitor out of incidents and off the status page. Monitors that are still compared with another tool are written like that. Take it out when they should count.
- `certWarnDays: 0` switches off the warning about a certificate.
- `ignoreUnfinished: true` keeps a heartbeat from firing for a run that starts and doesn't finish in time. Those made with 0.10.0 or older have it already, and keep it until you write `false`.

An app report asks a [named request](#named-requests) and turns the problems in its answer into checks; [monitoring](monitoring.md#what-an-app-says-about-itself) says what the fields mean. The two examples from there, with their requests:

```yaml
components:
  - slug: library
    name: Library
requests:
  - name: library-health
    description: What is wrong with the Library?
    class: read
    method: GET
    url: "https://library.example.org/api/health"
  - name: library-test-connections
    description: Do the Library's sign-ins work?
    class: operate
    method: POST
    url: "https://library.example.org/api/test-connections"
monitors:
  - name: Library health
    kind: app
    component: library
    intervalSeconds: 600
    config:
      request: library-health
      read:
        list: issues
        only: {severity: [warning, error]}
        id: [id]
        text: [message]
        link: wiki
      help: |
        Free up space on the storage host, or move the originals to the pool.
  - name: Library sign-ins
    kind: app
    component: library
    intervalSeconds: 86400
    timeoutSeconds: 300
    config:
      request: library-test-connections
      expectStatus: ["200-299", "400"]
      read:
        only: {isValid: ["false"]}
        id: [id]
        text: [validationFailures.errorMessage]
      help: |
        Sign in at the provider, make a new session and paste it into the app's settings.
```

An apply fails, and changes nothing, when it would leave an app monitor without a request it can use: a monitor in the files has to be usable, with a request that exists, is class `read` or `operate` and has no arguments. A switched-on monitor that isn't in the files fails the apply only when this apply takes its usable request away, including one that this apply gives back to the console; one that's switched off never does. If the request itself is skipped because its secret can't be used, the apply works. A request of that name that was there before stays in use. Without one, the monitor says that nobody could ask.

## Policy rules

`policyRules` is the list under **Responder > Policy**, in the order you write it. [The responder's page](responder.md#policy) says what rules do.

- Each entry in `args` is a regular expression that has to match the whole value. An empty one means that the argument isn't given, or is empty: `container: ''` is for scripts outside a container. Use single quotes, so that YAML leaves backslashes alone.
- A rule can let a command, a network connection or a repository change run without a person, if it [says exactly what it means](responder.md#rules-that-stand-in-for-a-person). That page has an example of each. For any host, write `runners: ["*"]`. Without `runners`, such a rule still asks.
- Firstline 0.14.0 and older asked for those three every time. If your files already have a rule that allows one and says all it has to, it starts to count when you upgrade. Check them first.

While any rule comes from files, the console can't change the list, so nobody can approve a [suggested rule](responder.md#suggested-rules) there. The suggestion shows the rule to add to your file and which rule it belongs above. Once it's in the file, the suggestion says that the rule allows this already. Decline it then, or leave it to end after its 14 days.

## Repository credentials

Give each repository a unique lowercase name with single dashes between words. Use the [GitHub App](#github-app) or a token or deploy key that can only read that repository. For HTTPS, set `DEPLOY_READ_TOKEN` in the example above. The username defaults to `git`. For SSH use these fields instead, with a private key without a passphrase and the server’s known_hosts lines from a trusted source.

```yaml
repositories:
  - name: deploy
    url: ssh://git@git.example.invalid/team/deploy.git
    branch: main
    credential:
      privateKey: "${DEPLOY_READ_KEY}"
      knownHosts: "${DEPLOY_HOST_KEYS}"
```

For an HTTPS repository that anyone can read, write `public: true` in place of `credential`. Firstline then sends no credential. SSH always needs its key.

Both `credential` and `changes.token` expand environment variables. Firstline encrypts them separately. The description goes directly into the responder’s brief as guidance from you. Keep secrets out of it and out of the URL. See [security](security.md#repositories) for what to hide.

### GitHub App

If an admin [connected GitHub in the console](responder.md#connect-github), omit the top-level `githubApp` block. The repository can still use the app. If the app is missing, admins see a configuration problem and the rest of the file still applies.

To set up the app yourself, go to **Developer settings → GitHub Apps → New GitHub App** in the owning account or organisation. Use the console as the homepage, turn off the webhook, subscribe to no events and keep the app private. Grant Contents read access for Git and Actions write access for workflows as needed. Install the app on the selected repositories. Generate a private key and put the complete PEM, including line breaks, in `GITHUB_APP_KEY`. Use the numeric app ID, not the client ID.

```yaml
githubApp:
  id: 12345
  privateKey: "${GITHUB_APP_KEY}"
  installation: 67890
  server: https://git.example.invalid
repositories:
  - name: deploy
    url: https://git.example.invalid/team/deploy.git
    branch: main
    credential: {githubApp: true}
    changes:
      githubApp: true
      branch: main
      workflow: apply.yml
      paths: ["apps/*/compose.yaml"]
```

Omit `server` for GitHub.com. Set `installation` to the number shown in the installation settings URL to restrict access to that installation. It changes when you install the app again. Otherwise Firstline looks up the installation for each repository. Choose the app independently for Git and workflow access. Leave out `changes` to allow reads alone. Rotating the key or replacing the app invalidates approvals that used it.

### Allowing proposals

To let an admin approve edits on GitHub, add this block inside the repository entry, alongside `branch` and `credential`.

```yaml
changes:
  branch: main
  workflow: apply.yml
  paths: ["apps/*/compose.yaml", "probes/*.yaml"]
  token: "${DEPLOY_WORKFLOW_TOKEN}"
```

The repository URL must include the owner and repository name. The read branch and the change branch may differ. Give the workflow file name alone and at least one relative pattern. Patterns match the whole path, respect case and use a star for characters within one directory. Hidden files always stay hidden.

Replace `token` with `githubApp: true` to use the app. If you supply a token, use a separate fine-grained token for this repository alone, with **Actions: write** and nothing else. [What it can still do](responder.md#the-token). Include it in the file even for a public repository. On API updates, omit the token to keep it at the same URL. Supply it again if the URL changes. Omitting the entire block turns proposals off.

The repository needs a [workflow that checks and applies changes](responder.md#what-the-repositorys-workflow-must-do). Review its guard before enabling proposals.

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

A matching console object keeps its ID and is adopted. Taking an adopted object out of the files releases it back to the console with its current values. An object the files created is deleted when you take it out, except that:

- a user is disabled and signed out
- a component with incident, maintenance or past status history stays, and the console can edit it. If its escalation policy leaves the files at the same time, it goes back to the default
- a source or monitor that was part of an incident is disabled and stays, so the incident keeps its record

To rename a source or heartbeat, change its name and keep its token or slug. It stays the same object. Other monitors are told apart by name only.

Files that define nothing are refused, because a failed mount looks the same. To remove everything the files created, leave one file that says `components: []`.

Omit `name`, `timezone` or `hours` to let the person change that field in the console. Applying the files preserves their choice. For new users the defaults are their email address, UTC and round-the-clock coverage. An explicit `hours: []` keeps round-the-clock coverage under file control. Whether somebody [approves with a passkey](passkeys.md#ask-for-it-before-you-approve) is up to them in their profile, and `approve: true` for a chat in a file doesn't get around it.

Files can't set passwords. An admin who comes from a file signs in through single sign-on, or with a password set by `firstline reset-password <email>`. Files that would take away the last admin who has a password or has signed in through single sign-on are refused.

For a GitHub publish target, set `repository` to `owner/repo`, optionally set `branch` (default `gh-pages`), and use `secretName` to name a stored access token. For S3 set `bucket`, `endpoint`, `region` and `secretName`. The stored credential is a JSON object with `accessKey`, `secretKey` and optionally `sessionToken`. Both targets accept a `prefix`. Give each target a location of its own. If a directory target already has a file that a page needs to go in, and Firstline didn't publish it, publishing is refused. Leave `.firstline-manifest.json` alone: it lists which files are Firstline's.

## Plugins

```yaml
plugins:
  - from: plugins/acme-1.0.0.json
    sha256: 9f2c41d80a6be2f1c7d3954e8b0f6a2d41c97e35b8f0d6a19e2c74b5830fd16a
```

`from` is a path inside this directory, or an address that starts with `https://`. `sha256` is the digest that `firstline plugin show` prints, and that the plugin's page in the console shows. A file with another digest is refused, and then nothing of the files is applied. An address isn't read again once its file is installed, so it can go away later. Files that aren't `.yaml` or `.yml` aren't read as config files, so a plugin's file can stand beside them.

This installs the plugin and adds nothing from it. Pick what you want on its page in the console, or let `firstline plugin show --content` print its requests, runbooks and check rules for these files. In the console a plugin from the files can't be updated, switched off or removed. Taking it out of the files removes it. If somebody picked something from it, the plugin stays with that and belongs to the console from then on, and the files take it up again if it comes back. [Plugins](plugins.md) has the rest.

## Named requests

An admin can define a store, give a secret a local name and let the responder ask one question. Only a store's login fields, here `clientId` and `clientSecret`, expand environment variables. Leave `address` out of its `config` for the American Infisical cloud. Set it to `https://eu.infisical.com` for the European one, and otherwise to the address of [your own server](responder.md#secrets-in-infisical). A reference needs both a store and a key. In Infisical, the key is the secret's name in the folder. To use a secret already stored in Firstline, give its name and hosts and leave out both fields.

```yaml
secretStores:
  - name: operations
    kind: infisical
    askForKeys: true
    config:
      projectId: jobs
      environment: prod
      folder: /diagnostics
      clientId: ${INFISICAL_CLIENT_ID}
      clientSecret: ${INFISICAL_CLIENT_SECRET}
secrets:
  - name: queue_read
    description: Read job counts only.
    hosts: [jobs.example]
    runners: [edge]
    store: operations
    key: QUEUE_READ
requests:
  - name: queue-length
    description: How many jobs are waiting for a worker?
    class: read
    ask: always
    method: GET
    url: "https://jobs.example/queues/{queue}"
    headers:
      Authorization: "Bearer {{secret.queue_read}}"
    args:
      queue:
        description: Queue to check
        values: [images, mail]
    answer:
      fields:
        - {name: Waiting, path: counts.waiting}
        - {name: Workers, path: workers.*.state}
      limit: 10
```

`askForKeys` lets the responder search the names of all keys that the store's login sees, and [ask an admin for one](responder.md#a-script-that-needs-another-key) for a single script. Leave it out and the responder only knows what's under `secrets`.

[1Password](responder.md#secrets-in-1password) needs the address of your Connect server and a token for it. A key is a secret reference: vault, item, section if you like, and field.

```yaml
secretStores:
  - name: vault
    kind: onepassword
    config:
      address: https://connect.example.com
      token: ${OP_CONNECT_TOKEN}
secrets:
  - name: photos_read
    hosts: [photos.example]
    store: vault
    key: op://Firstline/Photos/password
```

Use a lowercase slug for a request. The tool here is `request_queue-length`. Each argument takes either a list of strings or a `pattern` that must match the whole string. Put an argument in one whole path segment, one query value or a string in the JSON `body`. Write the body as YAML, or as a string of JSON text to keep every character. Secret names go in header values and JSON strings only. Hosts match the address exactly, including any written port. An empty list allows no requests. The optional `runners` list has the exact names of the runners that may receive the secret, for scripts and for requests sent from them. An omitted or empty list allows none. For Basic authentication, store the full `user:password` pair and use `Authorization: "Basic {{secret.login}}"`. Firstline encodes the pair before sending it.

Paths use dots between keys. Use `workers.0.state` for the first worker and `workers.*.state` for all of them. The default limit is 20 items per path and the maximum is 100. Selecting an object includes its contents, so prefer individual fields. Use `answer: {text: true}` for up to 4 KiB of text. Omit the answer for just the status and duration.

To send a request from a runner, add `runner` with its exact name. Leave it out to send from the server.

```yaml
requests:
  - name: photos-jobs
    description: How far behind are thumbnails and imports?
    class: read
    runner: photos-host
    method: GET
    url: "http://photos:2283/api/jobs"
    answer:
      fields:
        - {name: Thumbnails, path: thumbnails.waiting}
        - {name: Imports, path: imports.waiting}
```

The address has to be under `requests` in [that runner's own file](runners.md#sending-a-named-request). Each secret in the request has to allow both the host and the runner. The file applies even if the runner isn't there yet or doesn't list the address. Then the request isn't sent and says why.

Use `read`, `operate` or `write` according to the effect on the app. Every request defaults to `ask: always`. Choose `ask: policy` to let the normal rules decide. A deny still stands. File entries follow the same adoption, removal and preview rules as repositories.
