# Getting started

You need Docker, and about fifteen minutes.

## 1. Start it

```sh
curl -fsSLO https://raw.githubusercontent.com/zackpollard/firstline/main/deploy/compose/compose.yaml
docker compose up -d --wait
docker compose logs firstline | grep -F 'No enabled admin can sign in. Set up an admin account'
```

Open the `url` from the log, normally <http://localhost:8080/app/setup> on the Docker host. Copy the separate `token` value into the form. If you set `FIRSTLINE_SETUP_TOKEN`, use that value instead. To open it from another computer, run `ssh -L 8080:localhost:8080 <docker host>` there first. Setup closes when an enabled admin can sign in.

Put Firstline behind a reverse proxy with HTTPS if anyone but you will use it. Phone notifications from the browser and [passkeys](configuration.md#passkeys) need HTTPS too. The Compose file listens on loopback. For a proxy on the same host, set `FIRSTLINE_PUBLIC_URL` to the HTTPS address and trust only the proxy's address in `FIRSTLINE_TRUSTED_PROXIES` before starting the server. [Configuration](configuration.md) has every setting.

Other ways to run it: [Docker Swarm](../deploy/swarm/stack.yaml), [Kubernetes](../deploy/helm/firstline), or [Postgres instead of SQLite](../deploy/compose/postgres.yaml).

## 2. Say what you run

Under **Components**, add the things people depend on: Photos, Mail, Files. Mark them public to show them on the status page.

Add the things *those* depend on as well, such as the host or the database, and leave them internal. Then say what depends on what. That's what turns forty alerts from one dead host into a single incident with the cause named. If you find the connection later, you can [merge two incidents](incidents.md#merge-two-incidents).

## 3. Say what checks it

Under **Signals > Monitors**, add what Firstline should watch: web addresses, ports, machines that answer a ping, DNS names, jobs that report when they've run, and what apps say about themselves. Say which component each belongs to. That's all the monitoring you need, and [Monitoring](monitoring.md) has the rest of it.

Coming from Uptime Kuma or Healthchecks? [Bring everything over at once](monitoring.md#moving-from-another-tool). It runs beside the old tool until you've compared the two.

Firstline takes alerts from other tools as well. Under **Signals**, connect Alertmanager, Grafana, Netdata, Uptime Kuma, Healthchecks, or anything that can send a webhook. It shows the address to paste and exactly where it goes. Checks appear as they report in. Map them to components, or write rules that do it by name, so a check you add next year is mapped before it ever fires.

Each source can have 5,000 checks. At the limit, the checks it has keep working, and Firstline drops alerts for new ones and says so under **Signals**. A request gets HTTP 422 if every alert in it was dropped.

Another tool that dies goes quiet, and quiet looks like good news. For each one you connect, add a **heartbeat** under **Signals > Monitors**, have the tool call it every minute or so, and put it on an internal component marked critical. In Alertmanager, that's a webhook for an alert that always fires, such as `Watchdog`. In Uptime Kuma, it's an HTTP monitor pointed at the heartbeat's address.

## 4. Be reachable

In your profile, set your time zone and the hours you want to be paged for ordinary things. Serious incidents ignore them; **Settings > Paging** says what counts as serious.

Under **On call**, add a way to reach you and send a test. Pushover and ntfy are the loudest, but both only sound on a silent phone once you've turned that on. [A phone that wakes you](phone.md) has the steps, and a test for the night. With Pushover, or a bot in [Telegram](telegram.md), [Slack](slack.md) or [Discord](discord.md), you can acknowledge from the message even when Firstline can't be reached from the internet. In Pushover that goes for every page but one that can wait.

You can also build [the Android app](android.md) and pair it under **On call > Channels**. The iPhone app is being tested. It isn't available yet.

## 5. Put the responder to work

Under **Responder**:

1. **Install Claude Code.** One button runs Anthropic's installer inside Firstline's own storage.
2. **Sign it in**, with an API key, or with your Claude account:
   ```sh
   docker compose exec firstline firstline claude login
   ```
   For a busy installation use an API key. Subscription limits assume one person's ordinary use.
3. **Test it**, then turn it on. It starts in observe mode, where it investigates and proposes, and every action waits for you.

Then [add a runner](runners.md) to each host it should be able to look at. Monitors can check from there, too.

## 6. Break something

Stop a container on purpose, one nobody will miss, and watch. Check that the incident names the right component, that the status page says something sensible, that your phone rings when it should, and that what the agent wants to do is what you'd want.

Do this again whenever you change the policy. It's the only test that counts.

## 7. Watch the watcher

Firstline can't tell you that it's down itself, or that its own checks have stopped. Run [the watchdog](../deploy/compose/watchdog.yaml) on another machine, or [on Cloudflare](../deploy/cloudflare) if you don't have one. The same place has a Worker that keeps your status page up when Firstline's own machine isn't. If something has to happen while Firstline is down, [give the watchdog a button for it](../internal/watchdog/README.md#actions).

To keep the status page up when Firstline isn't, publish a static copy of it to S3, Cloudflare R2, GitHub Pages or a folder, under **Settings > Publishing**, and point the public address at the copy.
