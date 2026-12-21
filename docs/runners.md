# Runners

A runner is a small program on each host the responder should reach. It connects out to Firstline, so it needs no open port, and Firstline needs no SSH key for the host.

Two things decide what can happen on a host. Firstline's [policy](responder.md#policy) says what the responder may ask for. The runner's own file, on the host, says what's possible there at all. The runner checks its file whatever Firstline says, so even a Firstline that has been broken into can't go beyond it.

## Add a host

In the console, go to **Responder > Runners** and choose **Enrol a host**. It shows a command with a token that works once. Run it on the host. [`deploy/compose/runner.yaml`](../deploy/compose/runner.yaml) does the same with Compose.

The runner needs the Docker socket for the Docker tools, and the host's filesystem mounted read-only for files, the journal and disk use. Leave out what you don't want it to have: tools whose needs aren't met aren't offered.

Access to the Docker socket is as good as root on the host. The runner only uses it for the calls its file allows, but anything that can replace the runner's own files could do more.

## What's allowed

Without a file, a runner can report host information, disk usage and busy processes. It can also report ZFS pool health if `zpool` is installed. Say which containers, units and files it may look at, and which tools may act.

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

# Your own actions. Each becomes a tool with no arguments.
scripts:
  rerun-backup:
    command: [/usr/local/bin/backup, --now]
    class: operate
    timeout: 8m
```

Upgrade the runner first. Older runners refuse the `read_only` key. A name in either list can be read. A match under `read_only` always prevents direct Docker or systemd actions, even if the top-level list matches too. Before a restart the runner asks systemd for the unit's real name and its aliases. If `read_only` has any of them, it refuses. It also refuses when systemd doesn't answer. `systemd_failed` marks a unit as read-only in the same way. Otherwise it restarts the unit by its real name. To cover every instance of a template, use a pattern such as `backup@*`. Scripts, shell commands and Compose projects have their own permissions.

`docker_list` and `docker_inspect` show creation time, Compose project and service, image version, revision and source, and any Doco-CD deployment details. A long `docker_list` keeps every container and its read-only mark, and ends a line with `...` where it left out the rest. With hundreds of long names it shows only those and says so. If they take more than 48 KiB by themselves, it cuts out the middle. Compare `deployedRevision` with the deployment repository. `imageRevision` describes the image build.

The executable must be installed where the runner runs, inside its container if you use one. You write exactly what runs, and the responder can only decide whether to run it. The class tells the policy how careful to be: `read`, `operate` (safe to repeat, easily undone), `write` (changes data or settings) or `dangerous`.

Each script gets five minutes by default. Set `timeout` to a duration such as `90s` or `8m30s`, in whole milliseconds from `1ms` to `15m`. The runner advertises this limit to Firstline, which allows that much execution time plus ten seconds for the result to arrive. The runner stops at the earlier of the signed deadline and its local limit. Built-in tools keep their own limits. Upgrade the server before using custom timeouts on runners.

There's also a `shell` tool for running any command. It's off unless the file enables it, runs only commands that match a pattern you list, and the default policy refuses it as well.

## Kubernetes

A runner in a pod talks to its own cluster's API. For an existing Helm release named `firstline` in the current namespace, set `FIRSTLINE_RUNNER_TOKEN` to the enrolment token from the console. Run these commands from the repository root.

```sh
kubectl create secret generic firstline-runner --from-literal=token="$FIRSTLINE_RUNNER_TOKEN"
helm upgrade firstline deploy/helm/firstline --reuse-values --set runner.enabled=true
```

It can list and describe workloads and read their logs, in the namespaces under `runner.namespaces`: the release's own unless you say otherwise. It never reads Secrets. `runner.operate=true` also lets it restart a workload and delete a pod.

## If a host is compromised

Choose **Cut off** on the runner in the console. Its connection is cut at once and its key never works again. Other hosts aren't affected: each has its own key, and what one runner says about its tools applies only to itself.
