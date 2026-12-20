# Runners

A runner is a small program on each host the responder should reach. It connects out to Firstline, so it needs no open port, and Firstline never holds an SSH key.

Two things decide what can happen on a host. Firstline's [policy](responder.md#policy) says what the responder may ask for. The runner's own file, on the host, says what's possible there at all. The runner checks its file whatever Firstline says, so even a Firstline that has been broken into can't go beyond it.

## Add a host

In the console, go to **Responder > Runners** and choose **Add a host**. It shows a command with a token that works once. Run it on the host. [`deploy/compose/runner.yaml`](../deploy/compose/runner.yaml) does the same with Compose.

The runner needs the Docker socket for the Docker tools, and the host's filesystem mounted read-only for files, the journal and disk use. Leave out what you don't want it to have: tools whose needs aren't met aren't offered.

Access to the Docker socket is as good as root on the host. The runner only uses it for the calls its file allows, but anything that can replace the runner's own files could do more.

## What's allowed

Without a file, a runner reports load, memory and disks, and nothing about your services. Say which containers, units and files it may look at, and which tools may act.

```yaml
# /etc/firstline/runner.yaml. Changes are picked up without a restart.
tools:
  enable: [docker_restart, systemd_restart]
  disable: [processes]

# Names the enabled tools may act on. * matches anything.
containers: ["photos-*", mail]
units: [nginx.service]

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
```

Scripts are the best way to allow something unusual. You write exactly what runs, and the responder can only decide whether to run it. The class tells the policy how careful to be: `read`, `operate` (safe to repeat, easily undone), `write` (changes data or settings) or `dangerous`.

There's also a `shell` tool for running any command. It's off unless the file enables it, runs only commands that match a pattern you list, and the default policy refuses it as well.

## Kubernetes

A runner in a pod talks to its own cluster's API. The Helm chart adds one when you set `runner.enabled=true` and put its token in a Secret:

```sh
kubectl create secret generic firstline-runner --from-literal=token=<token from the console>
helm upgrade firstline deploy/helm/firstline --reuse-values --set runner.enabled=true
```

It can list and describe workloads and read their logs, in the namespaces under `runner.namespaces`: the release's own unless you say otherwise. It never reads Secrets. `runner.operate=true` also lets it restart a workload and delete a pod.

## If a host is compromised

Choose **Revoke** on the runner in the console. Its connection is cut at once and its key never works again. Other hosts aren't affected: each has its own key, and what one runner says about its tools applies only to itself.
