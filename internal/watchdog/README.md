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

For environment-only configuration, set `FIRSTLINE_WATCHDOG_CORE`, `FIRSTLINE_WATCH_TOKEN` and `FIRSTLINE_WATCHDOG_WEBHOOK`. Other keys under `FIRSTLINE_WATCHDOG_` are `TOKEN` (overrides the shared token), `STATE`, `LISTEN`, `INTERVAL`, `TIMEOUT`, `AFTER`, `PAGING_AFTER`, `REPEAT` and `PING`. Channel keys are `NTFY` with optional `NTFY_TOKEN`, `TELEGRAM_TOKEN` with `TELEGRAM_CHAT_ID` and optional `TELEGRAM_USER`, `PUSHOVER_TOKEN` with `PUSHOVER_USER`, and `EMAIL` with the standard `FIRSTLINE_SMTP_*` settings. `ACTIONS` is the path of a file with [actions](#actions). Setting `FIRSTLINE_WATCHDOG_CONFIG` selects a YAML file instead.

The watchdog saves a delivery's next due time before the network call. Restarting during a send waits until that deadline to page again. If the state can't be read or saved, it logs that and goes on paging. Acknowledging a Telegram or Pushover page stops repeats on every channel until Firstline recovers or another problem lasts long enough to page for. Recovery goes to the channels that were paged.

## Actions

Some things can't wait until Firstline is back. If its machine also takes in your visitors, somebody has to send them another way while it's down. An action is a command of yours that a button in the watchdog's Telegram message runs:

```yaml
actions:
  - name: Move visitors
    description: Public names point straight home. It takes about two minutes.
    command: [bash, /actions/move-visitors.sh, home]
    timeout: 1m
```

Put that in the watchdog's file, or put only the list in a file of its own and name it in `FIRSTLINE_WATCHDOG_ACTIONS`.

- **When:** The buttons are under a page that says "Firstline is not responding". They keep working after somebody acknowledges it, until the watchdog says that Firstline is back to normal. If it pages about another problem before that, use the buttons under the newest page. While Firstline answers, rather use [its runners](../../docs/runners.md) instead.
- **How:** A press asks "Run this?" with the description, and only **Yes, run it** within five minutes runs it. The outcome comes back with the last line that the command wrote. Firstline's recovery message names what ran, because nothing undoes it.
- **Who:** In a private chat, the person in it. In a group, those whose numeric Telegram IDs you list in the channel's `user`, separated by commas. The watchdog doesn't start with actions in a group and no such list, or without a Telegram channel. Anybody in the group can still acknowledge.
- **Where:** The command runs on the watchdog, in its container and as its user, without a shell of its own. Mount what it needs, also a credential as a file. It doesn't get the watchdog's `FIRSTLINE_` variables.
- **Timeout:** A minute unless you set `timeout`, five at most. Nothing is watched meanwhile. A command that takes longer is stopped.

An action whose program isn't there is left out, and the log says so. The watchdog can't check more than that, such as whether the script is mounted. So try each action once before you need it: stop Firstline, wait for the page and press the button.
