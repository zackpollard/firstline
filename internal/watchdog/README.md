# Running the watchdog

Run `firstline watchdog --config watchdog.yaml` on a different machine. Mount the state file's parent directory on persistent storage. Give each watchdog its own Telegram bot so another poller cannot consume its acknowledgements. Replace the sample credentials before starting.

```yaml
core: https://firstline.example.org
token: replace-with-the-core-watch-token
state: /data/watchdog.json
listen: ":8081"
interval: 15s
timeout: 10s
after: 3m
pagingAfter: 5m
repeat: 5m
ping: https://checks.example.org/replace-with-check-id
channels:
  - kind: webhook
    url: https://alerts.example.org/watch
  - kind: ntfy
    url: https://ntfy.example.org/watchdog
    token: replace-with-bearer-token
  - kind: telegram
    token: replace-with-bot-token
    chatId: "-12345"
  - kind: pushover
    token: replace-with-app-token
    user: replace-with-user-key
  - kind: email
    to: operator@example.org
smtp:
  host: smtp.example.org
  port: 587
  tls: starttls
  username: watchdog
  password: replace-with-smtp-password
  from: watchdog@example.org
```

Keep at least one channel. Remove `ping` to disable the external heartbeat. The watchdog sends it after each healthy poll. Its own `GET /healthz` checks that the watchdog process is serving HTTP.

It pages when a problem lasts longer than `after`, or `pagingAfter` when Firstline can't deliver pages. Different problems that take turns page after the longer of the two.

For environment-only configuration, set `FIRSTLINE_WATCHDOG_CORE`, `FIRSTLINE_WATCH_TOKEN` and `FIRSTLINE_WATCHDOG_WEBHOOK`. Other keys under `FIRSTLINE_WATCHDOG_` are `TOKEN` (overrides the shared token), `STATE`, `LISTEN`, `INTERVAL`, `TIMEOUT`, `AFTER`, `PAGING_AFTER`, `REPEAT` and `PING`. Channel keys are `NTFY` with optional `NTFY_TOKEN`, `TELEGRAM_TOKEN` with `TELEGRAM_CHAT_ID`, `PUSHOVER_TOKEN` with `PUSHOVER_USER`, and `EMAIL` with the standard `FIRSTLINE_SMTP_*` settings. Setting `FIRSTLINE_WATCHDOG_CONFIG` selects a YAML file instead.

The watchdog saves a delivery's next due time before the network call. Restarting during a send waits until that deadline to page again. If the state can't be read or saved, it logs that and goes on paging. Acknowledging a Telegram or Pushover page stops repeats on every channel until Firstline recovers or another problem lasts long enough to page for. Recovery goes to the channels that were paged.
