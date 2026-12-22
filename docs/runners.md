# Runners

A runner is a small program on each host the responder should reach. It connects out to Firstline, so it needs no open port, and Firstline needs no SSH key for the host.

Two things decide what can happen on a host. Firstline's [policy](responder.md#policy) says what the responder may ask for. The runner's own file, on the host, says what's possible there at all. The runner checks its file whatever Firstline says, so even a Firstline that has been broken into can't go beyond it.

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

# Where http_check and tcp_check may connect.
network: ["localhost:8080", "photos.example.com:443"]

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

## Host storage and logs

The Compose example mounts `/:/host:ro,rslave` so the runner sees the host mount table, local filesystems and later mounts. `disk_usage` skips network shares by type, names them and checks each local filesystem for up to half a second. A missing or different mount is “not visible”, unless another mount of the same filesystem can be read. A ZFS pool gets one line with its free space, from the pool's own root dataset when the runner can see it. Another dataset's quota or reservation can make the figure different from the pool's, and the line says so. Inodes appear at 10% free or less.

For journal access, uncomment the journal group in Compose and set `JOURNAL_GID` to the number from `getent group systemd-journal | cut -d: -f3` on the host. Recreate the runner. No privileged mode or system bus is needed. For just the journal, mount the host's `/etc/machine-id` and `/var/log/journal` at the same paths under `/host`, read-only. For volatile logs use `/run/log/journal` instead. Keep `FIRSTLINE_RUNNER_HOST_ROOT=/host`.

`journal` accepts a unit in `units` or `read_only.units`. Set `kernel: true` at the top level to also allow `unit: kernel`. Use `boot: -1` for the previous boot, or `unit: boots` for the last five boot records. A shutdown request doesn't prove shutdown completed. An unknown ending can mean missing logs. A journal without any files the runner can see is an error, not an empty result. When nothing matches, the answer says when the journal starts, because older entries are gone.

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

Choose **Cut off** on the runner in the console. Its connection is cut at once and its key never works again. Other hosts aren't affected: each has its own key, and what one runner says about its tools applies only to itself.

## Commands that need approval every time

Upgrade the server and runner first. Both features are off by default. Even enabling every tool under `tools.enable` leaves them off. Enable only the part you need.

```yaml
containers: [app]
commands:
  docker: true
  networks: [edge]
  host: false
```

This allows `docker_network_connect` for the named network. The container must also carry the Docker label `firstline.network-connect=true`. Keep that label off Firstline and the runner. A match under `read_only.containers` always refuses the connection. Use `docker_inspect` to get the container’s full `Id` and `Image`. The runner checks both again and asks Docker to connect by ID. It resolves the network name at execution time.

If an app lost its network, first check which network it belongs to. Approve the connection, check the result, then use the existing `docker_restart` only if the app still needs it. To undo the connection, a host operator can run `docker network disconnect edge app`. Start, stop and restart keep their own settings and policy. The runner uses the Docker API so it needs no Docker command line and can check each target. There is no general Docker command or removal tool.

Set `commands.host: true` to offer `run_command`. The default dangerous action rule still denies it. To use it, put an ask rule for this tool before that deny. A person must approve each script, even if a rule would allow it. The runner starts `/bin/sh -c` in `/` as its own user, with only `PATH=/usr/bin:/bin` and `LANG=C` in the initial environment. In a container it runs inside the runner container. Give a limit of 1 to 120 seconds. Output includes the exit code and elapsed time.

The runner kills the process group when the script ends or times out. A program that creates a separate session can survive. Do not approve background services. Do not put secrets in commands. Named requests still run on the server.
