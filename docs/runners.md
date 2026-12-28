# Runners

A runner is a small program on each host the responder should reach. It connects out to Firstline, so it needs no open port, and Firstline needs no SSH key for the host.

Two things decide what can happen on a host. Firstline's [policy](responder.md#policy) says what the responder may ask for. The runner's own file, on the host, says what's possible there at all. The runner checks its file whatever Firstline says, so even a Firstline that has been broken into can't go beyond it. It can use all that the file allows, though. With [`monitors: true`](#monitors) it can find out more than you may expect. With [`ask_for_the_rest: true`](#ask-for-what-isnt-listed) it can go beyond the lists too, and the file only keeps out what it says no to.

## Add a host

In the console, go to **Responder > Runners** and choose **Enrol a host**. It shows a command with a token that works once. Run it on the host. [`deploy/compose/runner.yaml`](../deploy/compose/runner.yaml) does the same with Compose.

The runner needs the Docker socket for the Docker tools, and the host's filesystem mounted read-only for files, the journal and disk use. Leave out what you don't want it to have: tools whose needs aren't met aren't offered.

Access to the Docker socket is as good as root on the host. The runner only uses it for the calls its file allows, but anything that can replace the runner's own files could do more.

## What's allowed

Without a file, a runner can report host information, disk usage and busy processes. It reads pool states from `/proc/spl/kstat/zfs` when available. Install `zpool` on the runner for disks and error counts. Say which containers, units and files it may look at, and which tools may act.

```yaml
# Set FIRSTLINE_RUNNER_CONFIG=/etc/firstline/runner.yaml. The runner checks for changes every two seconds.
tools:
  enable: [docker_restart, systemd_restart]
  disable: [processes]

# Names the enabled tools may act on. * matches anything.
containers: ["photos-*", mail]
units: [nginx.service]
read_only:
  containers: ["photos-db"]
  units: ["backup-*"]

# Files and folders that can be read. Links that lead outside are refused.
paths: [/var/log, /etc/nginx]

# Where http_check, tcp_check and monitors may connect.
network: ["localhost:8080", "photos.example.com:443"]

# Where named requests may be sent from here. Exact addresses only.
requests: ["http://photos:2283", "https://status.internal"]

# Let Firstline's monitors check those addresses from here.
monitors: true

# Compose projects that may be brought up again. In a container, mount each one at the
# same path as on the host.
projects: [/srv/photos]

# Your own actions. Each becomes a tool.
scripts:
  rerun-backup:
    command: [/usr/local/bin/backup, --now]
    class: operate
    timeout: 8m
```

Upgrade the server first, then the runner before editing its file. Older runners refuse the `read_only` key. A name in either list can be read. A match under `read_only` always prevents direct Docker or systemd actions, even if the top-level list matches too. Before a restart the runner asks systemd for the unit's real name and its aliases. If `read_only` has any of them, it refuses. It also refuses when systemd doesn't answer. `systemd_failed` marks a unit as read-only in the same way. Otherwise it restarts the unit by its real name. To cover every instance of a template, use a pattern such as `backup@*`. Scripts, shell commands and Compose projects have their own permissions.

`docker_list` and `docker_inspect` show creation time, Compose project and service, image version, revision and source, and any Doco-CD deployment details. A long `docker_list` keeps every container and its read-only mark, and ends a line with `...` where it left out the rest. With hundreds of long names it shows only those and says so. If they take more than 48 KiB by themselves, it cuts out the middle. Compare `deployedRevision` with the deployment repository. `imageRevision` describes the image build.

The executable must be installed where the runner runs, inside its container if you use one. The executable is fixed. The responder can supply only the arguments you declare. The class tells the policy how careful to be: `read`, `operate` (safe to repeat, easily undone), `write` (changes data or settings) or `dangerous`.

Each script gets five minutes by default. Set `timeout` to a duration such as `90s` or `8m30s`, in whole milliseconds from `1ms` to `15m`. The runner advertises this limit to Firstline, which allows that much execution time plus ten seconds for the result to arrive. The runner stops at the earlier of the signed deadline and its local limit. Built-in tools keep their own limits. Upgrade the server before using custom timeouts on runners.

There's also a `shell` tool for running any command. It's off unless the file enables it, runs only commands that match a pattern you list, and the default policy refuses it as well.

## Ask for what isn't listed

The runner refuses what its file doesn't list, and nobody can approve it from Firstline. If you'd rather be asked, add one key:

```yaml
ask_for_the_rest: true

# Free to use, as far as your rules allow.
paths: [/var/log]
containers: ["photos-*"]

# Still refused, also with an approval.
read_only:
  containers: ["photos-db"]
tools:
  disable: [docker_stop]
commands:
  host: false
```

**With this key, the list no longer protects the host from the server.** Whoever has the server's signing key can use everything the list kept out, without asking anybody. Read [what that means](security.md#hosts-that-ask-for-the-rest) first. The key is off unless you write it.

What the file lists works as before. For anything else, the responder has to give a reason, and [a person has to approve it](responder.md#asking-for-what-a-host-doesnt-list), unless you allowed it already: another file, container, unit, address, disk, Compose project or namespace, the kernel's log, a tool that acts and isn't under `tools.enable`, or a command on the host, in any container or for any network. The default rules still refuse commands, and [Commands](#commands) says which rule to add.

**Before you add the key, look at what you allowed already.** Two things stand in for the person:

- **A rule** that [says exactly what it allows](responder.md#rules-that-stand-in-for-a-person). If one of yours allows `read_file` on `*` with the pattern `/etc/.*` for `path`, nobody is asked about a file in `/etc` on this host. Until now the runner refused it.
- **An approval for the rest of an incident.** Every call there that fits it goes through, listed or not.

Neither ends when the runner connects again or its file changes. So look through your rules under **Responder > Policy**, and in each open incident at what's **Allowed without asking, until this is resolved**. Change or take back what's too wide.

**What stays refused.** Nobody can approve these from Firstline:

- every tool under `tools.disable`;
- acting on what's under `read_only`. Reading it needs nobody;
- a script on the host with `commands.host: false`, connecting networks with `commands.docker: false`, and the kernel's log with `kernel: false`. You have to write `false`. Without the line, these can be asked for.

**What can't be asked for.** The `shell` tool still runs only what its own patterns allow. Named requests and monitors still go only to addresses under `requests` and `network`.

`docker_list` and `systemd_failed` then also name what you didn't list, marked `not listed, ask first`, because the responder couldn't ask for it otherwise. For a container that's its name and status, and for a failed unit its state. Everybody who sees the incident can read these names, and they're sent to the model.

What goes through is exactly what was asked for:

- A path that leads through a link isn't read. The answer says where it leads, so that the responder can ask for that.
- `http_check` doesn't follow a redirect to another host or port, unless that's listed.
- A request that waits, or was approved and hasn't started, ends when the runner connects again or its file changes, as for a command. The responder then has to ask again.

The runner still works as its own user, so it can't open a file that this user can't read. Output is masked as always.

**The order for an upgrade.** The server and the runner both need a version after 0.14.0. Upgrade every replica of the server first, then the runner. Look through your rules and approvals, and add the key last. An older runner refuses the whole file and stays away until the key is gone. A new runner with an older server refuses what isn't listed, as before.

## Monitors

With `monitors: true`, [monitors](monitoring.md#from-a-runner) can check web addresses, ports, pings and DNS names from this host. They reach only what's in `network`, also after a redirect, and nothing of theirs is written on the host. Upgrade the server first, then the runner before editing its file. Older runners refuse the key.

- A ping is allowed when its host is listed with any port. If the system refuses pings, the monitor says so, and [Monitoring](monitoring.md#what-it-checks) says what to set.
- A DNS name has to name the server to ask, listed as `10.0.0.1:53`.
- Requests can only be GET or HEAD, without headers, a login in the address or a body.

**With `monitors: true`, the server can find out what those addresses answer.** `http_check` only gives it the status. A monitor can also look for a text in the answer, and by trying one text after another, whoever controls the server can read a whole page. A DNS check returns the records it found. So put nothing on the list whose answer is a secret, such as a status page with a key in it that needs no login. The list is the same for `http_check` and for monitors.

Once a monitor or the component of a heartbeat uses a runner, Firstline watches the connection to it. It fires when the runner has been away for a minute. If the runner is connected but refuses or can't do its checks for five minutes, [another check](monitoring.md#when-nobody-can-look) tells you.

## Host storage and logs

The Compose example mounts `/:/host:ro,rslave` so the runner sees the host mount table, local filesystems and later mounts. `disk_usage` skips network shares by type, names them and checks each local filesystem for up to half a second. A missing or different mount is “not visible”, unless another mount of the same filesystem can be read. A ZFS pool gets one line with its free space, from the pool's own root dataset when the runner can see it. Another dataset's quota or reservation can make the figure different from the pool's, and the line says so. Inodes appear at 10% free or less.

For journal access, uncomment the journal group in Compose and set `JOURNAL_GID` to the number from `getent group systemd-journal | cut -d: -f3` on the host. Recreate the runner. No privileged mode or system bus is needed. For just the journal, mount the host's `/etc/machine-id` and `/var/log/journal` at the same paths under `/host`, read-only. For volatile logs use `/run/log/journal` instead. Keep `FIRSTLINE_RUNNER_HOST_ROOT=/host`.

`journal` accepts a unit in `units` or `read_only.units`. Set `kernel: true` at the top level to also allow `unit: kernel`. Use `boot: -1` for the previous boot, or `unit: boots` for the last five boot records. A shutdown request doesn't prove shutdown completed. An unknown ending can mean missing logs. A journal without any files the runner can see is an error, not an empty result. When nothing matches, the answer says when the journal starts, because older entries are gone.

## Sending a named request

Some apps can only be reached from their own network. A [named request](responder.md#ask-an-app-a-question) can be sent from the runner there instead of from the server. Upgrade every replica of the server and the runner first. Then list the address in the runner's file and pick the runner under **Sent from** in the request's settings.

```yaml
requests: ["http://photos:2283", "https://status.internal"]
```

Give the scheme, the host and any port that isn't the usual one, without a path. There are no patterns, and nothing is listed by default. The runner refuses every other address, whatever the server asks for, so `http://photos:2283` allows neither `https://photos:2283` nor another port. The list holds up to 100 addresses and is separate from `network`. A runner in a container finds another container by name only on a network they share.

A private address works once it's listed. So do loopback, link-local and cloud metadata addresses, but only written out as numbers, or as `localhost` for loopback. A listed name that turns out to lead to one of those is refused when the runner connects. Otherwise the runner trusts a listed name to resolve to the right place. Whoever controls its DNS decides where the request and its secrets go, so prefer HTTPS, where the certificate is checked as well.

The runner sends the request once, without a proxy, and follows no redirect. It has the same 20 seconds and 1 MiB as the server. It picks out the answer and masks the secrets itself, so nothing else of the answer leaves the host.

A request with a secret needs an entry under **Secret access** that allows both the address and this runner, and a runner connected over HTTPS or loopback. The runner's page shows which addresses it lists. `tools.disable: [http_request]` turns them all off. Only the request's own settings can send one: there is no tool for it that the responder or a person could call with an address of their own.

## Script arguments

Upgrade the server before using descriptions or arguments. Older servers reject new fields. The command stays on the host.

```yaml
scripts:
  backup:
    class: operate
    description: Copy one archive to the selected store.
    command: [/usr/local/bin/backup, "--store={store}", "{archive}"]
    args:
      store:
        description: Where to keep the copy
        values: [local, remote]
        default: local
      archive:
        description: Archive name
        pattern: '[a-z0-9_]+'
```

A script description can have up to 300 characters. Give each argument a description and exactly one of `values` and `pattern`. Patterns match the whole string. Only an explicitly listed value may start with a dash. Every argument needs a placeholder after the executable. Without a default it is required. Its name can't start with `firstline_`. Each command element stays one argument, even with spaces. Firstline does no shell expansion. Defaults apply before policy and approval. For example, match `store` in the rule's `args`. The descriptions and arguments of all scripts on a host can take 256 KiB together.

Scripts on several hosts can share a name and still differ. The form shows the chosen host's own description and arguments, and the responder sees those of each host.

## During deployment

The runner refuses `docker_restart` and `docker_stop` while health is starting or a container in the same Compose project is less than two minutes old. Check the logs and wait for deployment or migration to finish. A person running a tool in the incident room can explicitly accept the risk. Approving the responder's request cannot bypass this check. Starting a container is unaffected.

## Kubernetes

A runner in a pod talks to its own cluster's API. For an existing Helm release named `firstline` in the current namespace, set `FIRSTLINE_RUNNER_TOKEN` to the enrolment token from the console. Run these commands from the repository root.

```sh
kubectl create secret generic firstline-runner --from-literal=token="$FIRSTLINE_RUNNER_TOKEN"
helm upgrade firstline deploy/helm/firstline --reuse-values --set runner.enabled=true
```

It can list and describe workloads and read their logs, in the namespaces under `runner.namespaces`: the release's own unless you say otherwise. It never reads Secrets. `runner.operate=true` also lets it restart a workload and delete a pod.

## If a host is compromised

Choose **Cut off** on the runner in the console. Its connection is cut at once and its key never works again. Monitors that it checked become unknown, and don't move to another place by themselves. Other hosts aren't affected: each has its own key, and what one runner says about its tools applies only to itself.

## Commands

Upgrade the server and runner first. Both features are off by default. Even enabling every tool under `tools.enable` leaves them off. Enable only the part you need. With [`ask_for_the_rest: true`](#ask-for-what-isnt-listed) both can be asked for without this section.

```yaml
containers: [app-web]
commands:
  containers: ["app-*"]
  docker: true
  networks: [edge]
  host: false
```

This allows scripts inside containers matching `app-*` and allows `docker_network_connect` to connect them to `edge`. Leave out `docker` or `networks` to allow scripts alone.

The runner's file isn't enough. Your approval rules have a say too, and the default rule "Arbitrary commands" denies every `run_command`, in a container as well as on the host. To use it, add a rule for the tool `run_command` with the effect "Ask first", or `ask` in a file, and place it above "Arbitrary commands". A person then approves each script. `docker_network_connect` asks by default. A rule can only let either of them run without a person if it [says exactly what it means](responder.md#rules-that-stand-in-for-a-person).

The top-level `containers` list grants neither permission. A match under `read_only.containers` always wins. Use narrow patterns and exclude Firstline and the runner. The runner refuses itself when its hostname is the start of its Docker ID or the ID appears in a Docker mount in `/proc/self/mountinfo`. With a custom hostname and no identifying mount it cannot tell. Protect it explicitly.

For a script inside a container, give the name as `container`, the full `Id` as `containerId`, `Image` as `image` and `Config.User` as `user` from `docker_inspect`. Use `root` for an empty user. Docker runs the script with that user and the container’s working directory and environment, without a terminal or added privileges. The image needs `/bin/sh`. Both actions check the full ID and image again and address the container by ID. Network names are resolved when the action runs.

If an app lost its network, first check which network it belongs to. Approve the connection, check the result, then use the existing `docker_restart` only if the app still needs it. A container of Docker Compose gets the names back that Compose gives it: the container's and the service's, from its label `com.docker.compose.service`. So others find it by its service name again. Docker forgets what else the Compose file asked for on that network once the container is off it, such as more aliases or a fixed address. The result says so, and creating the container again brings it back. To undo the connection, a host operator can run `docker network disconnect edge app`. Start, stop and restart keep their own settings and policy. The runner uses the Docker API so it needs no Docker command line and can check each target. There is no general Docker command or removal tool.

Set `commands.host: true` to allow `run_command` without a container. Without one the runner starts `/bin/sh -c` in `/` as its own user, with only `PATH=/usr/bin:/bin` and `LANG=C` in the initial environment. If the runner itself is in a container, the script runs in there. Give a limit of 1 to 120 seconds. Output includes the exit code and elapsed time.

On the host the runner kills the script's process group when the script ends or has to stop. Inside a container it reads the shell’s process ID and uses a second Docker exec to kill the group, but only when the script has to stop. The shell in the image does that, so the image needs no `kill` program. What a script leaves in the background of a container keeps running after a normal end. If the runner cannot confirm the kill within ten seconds, use the reported Docker exec ID to investigate. A program that creates a separate session can survive either way. Do not approve background services. Do not put secrets in commands.

A script has to stop when its time is up, when Firstline stops it, when the runner is shut down or when it loses the connection to Firstline. The result says which. If you edit the runner's file while a script runs, or the script changes which tools the host has, the runner waits for it to end and then tells Firstline about the new list. An edit that no longer allows the script stops it within a few seconds.

If Docker refuses to start a script or to connect a network, the result says that it didn't run and gives Docker's reason.

Firstline keeps what came of each command, as it does for a restart. [What happened after an action](responder.md#what-happened-after-an-action) explains the outcomes.


### Secrets for scripts

In Settings, under Secret access, list each runner by its exact name. This permits delivery both to the runner user and inside any container allowed for scripts there. Hosts are for [named requests](#sending-a-named-request), and one sent from a runner needs both. A runner allowed for a request can also be given the secret for a script that a person approves. No rule can approve a script with a secret. Both ends must support delivery and the runner’s server address must use HTTPS or loopback. Allowing plain HTTP for enrollment does not override this check.

Use `secrets: "TOKEN=metrics-key, FIRSTLINE_SECRET_OTHER=other-key"`. Give up to five different variables. Use `TOKEN`, `PASSWORD`, `API_KEY`, `SECRET` or `FIRSTLINE_SECRET_` followed by uppercase letters, digits or underscores, up to 64 characters in total. Each value needs at least eight non-padding characters and must be valid UTF-8 text without NUL, up to 8192 bytes. Standard input stays closed. Prefer programs that read their own environment. Expanding a variable into another program’s arguments may expose it in a process listing.

A secret that isn't allowed on the runner can still go to a single script there, if [an admin approves exactly that](responder.md#a-script-that-needs-another-key). `secrets` names one that's under Secret access, as above. A key that's only in a connected store goes in `keys`, exactly as `find_key` shows it:

```json
{"keys": [{"variable": "TOKEN", "store": "operations", "key": "QUEUE_ADMIN"}]}
```

`secrets` and `keys` together can fill five variables. A key can have up to 300 characters, all of them visible and on one line. The runner gets the variables and their values, and never the name of a key or a store, so this works with any runner that takes secrets.
