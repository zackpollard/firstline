# Configuration

Firstline has two kinds of settings. What the process needs to start comes from environment variables, listed here. Everything else (components, people, hours, policy, the responder, the status page) is set in the console, or in [config files](config-files.md) if you prefer it in git.

Any server variable can be given as `NAME_FILE` instead, naming a file that holds the value. That's how Docker and Kubernetes secrets work. Setting both is an error.

## Server

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_PUBLIC_URL` | `http://localhost:8080` | The address people use in a browser, with no path. Links in pages and emails start with it, and it decides whether cookies are HTTPS-only. [Passkeys](#passkeys) work at this address and no other. |
| `FIRSTLINE_LISTEN` | `:8080` | Address and port to listen on. |
| `FIRSTLINE_STATUS_HOST` | | Serve the public status page on this host name, and the console on every other one. Without it, the status page is at `/` and the console at `/app/`. |
| `FIRSTLINE_STATUS_URL` | | The address of the status page people use, when that's a [published copy](../deploy/cloudflare/README.md), such as `https://status.example.com`. It can have a path. Links to pages in emails, webhooks, feeds, `status.json` and the console then lead there. Links to confirm a subscription or unsubscribe still lead to Firstline, so it needs an address of its own that subscribers can reach. |
| `FIRSTLINE_TRUSTED_PROXIES` | | Addresses or ranges of reverse proxies, separated by commas. Only they are believed about a visitor's address, which the limits on sign-in, on status page sign-ups, on codes for the app and on job reports to unknown addresses use. |
| `FIRSTLINE_DATA_DIR` | `/data` | Holds the SQLite database, the generated key, Claude Code and its sign-in. |
| `FIRSTLINE_DATABASE_URL` | `sqlite://<data>/firstline.db` | `sqlite:///path/file.db` or `postgres://user:password@host/db`. |
| `FIRSTLINE_SECRET_KEY` | generated in the data directory | Seals stored credentials. At least 32 characters. Required with Postgres. If you lose it, stored credentials have to be entered again. |
| `FIRSTLINE_CONFIG_DIR` | | Directory of [config files](config-files.md), applied at start and when they change. |
| `FIRSTLINE_SETUP_TOKEN` | generated and logged | Needed to set up an admin while no enabled admin can sign in. Only generated tokens are logged. |
| `FIRSTLINE_WATCH_TOKEN` | | Lets the watchdog read `/watch`. Without it, that's off. |
| `FIRSTLINE_METRICS_TOKEN` | | Bearer token for Prometheus at `/metrics`. |
| `FIRSTLINE_METRICS_PUBLIC` | `false` | Serve `/metrics` without a token. |
| `FIRSTLINE_OUTBOUND_ALLOW` | | Private hosts that people who aren't admins may point their own paging channels at, such as a home ntfy server. A phone with the [Android app](android.md) needs its push service listed here too if that's on a private network, even an admin's phone. |
| `FIRSTLINE_REPLICA_ID` | host name | Names the machine an agent's session files are on. Keep it stable across restarts. |
| `FIRSTLINE_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `FIRSTLINE_LOG_FORMAT` | `text` | `text` or `json`. |

### Reverse proxies

With a proxy on the Docker host, publish `127.0.0.1:8080:8080` and forward requests to that port. Set `FIRSTLINE_TRUSTED_PROXIES` to the proxy's address as Firstline sees it. In Docker that may be the bridge gateway. Have the public-facing proxy overwrite `X-Forwarded-For` with the visitor's address. For a chain of proxies, trust each proxy in the chain and restrict direct access to Firstline.

Without that trust, visitors behind a proxy share one address and can lock each other out. Trusting an entire private network lets any client on it that can reach the port forge a visitor's address. A client can then evade sign-in and subscription limits or exhaust someone else's allowance.

A proxy that asks people to sign in before Firstline has to let these through without that, because no person is there to do it: `/ack/` and `/device/` for phones, `/hooks/` for Twilio, `/ingest/`, `/hb/` and `/ping/` for what reports, `/runner/`, `/mcp` and `/watch`. Each checks who's asking by itself.

### Certificates from your own authority

Firstline checks the certificate of everything it connects to, and knows the public authorities. If a server of yours has a certificate from an authority of your own, mount that authority's certificate into `/etc/ssl/certs`, as a file in PEM format with a name of its own:

```yaml
services:
  firstline:
    volumes:
      - ./home-ca.pem:/etc/ssl/certs/home-ca.pem:ro
```

Then recreate the container. The public authorities still count. The file has to be readable for the user with the ID 10001. With the Helm chart, put the certificates into a ConfigMap and set `certificates` to its name. This holds for secret stores, monitors, channels, single sign-on and everything else that Firstline itself connects to.

For a directory of its own, set `SSL_CERT_DIR` to `/etc/ssl/certs:/that/directory`. Firstline passes that variable and `SSL_CERT_FILE` on to Claude Code, so keep the public authorities in whatever you set.

### Passkeys

Everybody can add [passkeys](passkeys.md) in their profile, and then sign in with their face, a fingerprint or a PIN. They can also have Firstline ask for it before they approve something. Browsers only allow that at an `https://` address with a name, and at `http://localhost` on the same computer. They refuse IP addresses, also with HTTPS, and names without HTTPS. So give Firstline a name, put a reverse proxy with a certificate in front of it, and set `FIRSTLINE_PUBLIC_URL` to the address that people open. With [Caddy](https://caddyserver.com), which gets the certificate by itself, the whole configuration can be:

```
firstline.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

- The name doesn't have to be known outside your network. `firstline.home.arpa` works too, but only you can make a certificate for it, so each phone and computer has to trust your authority. If somebody clicks away the browser's warning about a certificate, the browser still refuses passkeys.
- A passkey belongs to the host name. If you change that in `FIRSTLINE_PUBLIC_URL`, nobody can sign in with the ones they have. They show up in the profile as made for the old name, and everybody adds new ones. Another port is fine.
- Whoever approves with a passkey sends its answer in the header `Firstline-Passkey`, of up to 32 KB and usually 1 KB. Caddy, nginx and Traefik pass it on as they are. If a proxy of yours only lets some headers through, add it. The console says so when it goes missing.
- After a new address nobody is asked for a passkey either, because nobody could answer. Firstline logs at the start how many people that concerns, and tells them through their channels. Each is asked again once they've added one for the new address.
- Passwords and single sign-on work as before. Nobody needs a passkey, and the sign-in page only offers them once somebody has one.

For somebody who has lost theirs, an admin removes them under **Settings > People**. If nobody can sign in to do that, two commands help, in the container:

```sh
docker compose exec firstline firstline remove-passkeys ada@example.com
docker compose exec firstline firstline reset-password ada@example.com
```

Both sign the person out everywhere. The first leaves the password and single sign-on alone, and they approve without a passkey until they turn that on again, and the second leaves the passkeys alone.

## Responder

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_ANTHROPIC_API_KEY` | | API key for either engine. It can also be stored in the console. |
| `FIRSTLINE_CLAUDE_VERSION` | the version this release was tested with | Which Claude Code release the console installs. |
| `FIRSTLINE_CLAUDE_BIN` | | Use a Claude Code you installed yourself, with its own sign-in. |

## Single sign-on

Works with any OpenID Connect provider. Register `<public URL>/api/v1/auth/oidc/callback` as the redirect address.

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_OIDC_ISSUER` | | The provider's issuer URL. Setting it turns single sign-on on. |
| `FIRSTLINE_OIDC_CLIENT_ID`, `FIRSTLINE_OIDC_CLIENT_SECRET` | | From the provider. |
| `FIRSTLINE_OIDC_TRUST_EMAIL` | `false` | Treat the provider's email as verified. Use only with a provider that checks ownership of addresses but omits `email_verified`, such as some Authentik installations. An enabled account from a config file with no password or existing link then links at first sign-in. |
| `FIRSTLINE_OIDC_NAME` | `single sign-on` | Text on the sign-in button. |
| `FIRSTLINE_OIDC_SCOPES` | `openid profile email` | Add `groups` if your provider needs it. |
| `FIRSTLINE_OIDC_ROLE_CLAIM` | `groups` | The claim that lists a person's groups or roles. Dots reach into nested claims. |
| `FIRSTLINE_OIDC_ADMIN_ROLE` | `firstline-admin` | Value that makes someone an admin. |
| `FIRSTLINE_OIDC_RESPONDER_ROLE` | `firstline-responder` | Value that makes someone a responder. |
| `FIRSTLINE_OIDC_VIEWER_ROLE` | `firstline-viewer` | Value that makes someone a viewer. |
| `FIRSTLINE_OIDC_DEFAULT_ROLE` | | Role for people whose claim has none of those. Without it they're refused. |

When a sign-in fails, the page says what to do and the server's log says why. The address ends in `?error=` and one of:

| Code | Meaning |
| --- | --- |
| `provider` | Firstline couldn't reach the provider, or its settings are wrong. |
| `state` | The sign-in took too long, finished already, or came back to another browser or address than it started from. Check `FIRSTLINE_PUBLIC_URL`. |
| `code` | The provider refused, for example because the person isn't allowed to use this application. |
| `exchange` | The provider rejected Firstline's client ID, secret or redirect address. |
| `identity` | The provider's answer was missing something or couldn't be verified. |
| `account` | Nobody here matches, the account is disabled, or the person has no role. |
| `link` | Linking has to start from your profile, in a session that's still signed in. |
| `recent` | Linking needs a sign-in from the last ten minutes. The page asks for one and goes back to your profile. |
| `unasked` | Somebody had to sign in again, and the provider let them through without asking. It should ask when it gets `prompt=login`, and otherwise say in `auth_time` when it last did. |

**If the provider itself shows an error when somebody has to sign in again,** such as before they add a passkey, its sign-in page may turn away people who are signed in already. In authentik that's "Not Found". Open the sign-in flow there and set **Authentication** to **No requirement**, which is what authentik's own flow has. Somebody who wasn't signed in to authentik yet may have to sign in twice in a row.

## Email

Used for email paging and status page subscribers.

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_SMTP_HOST`, `FIRSTLINE_SMTP_PORT` | port `587` | The mail server. |
| `FIRSTLINE_SMTP_USERNAME`, `FIRSTLINE_SMTP_PASSWORD` | | Leave out if it needs no sign-in. |
| `FIRSTLINE_SMTP_FROM` | | Sender, such as `Firstline <firstline@example.com>`. |
| `FIRSTLINE_SMTP_TLS` | `starttls` | `starttls`, `tls` or `none`. |

## Runner

Set on each host that runs `firstline runner`. Only the enrolment token also accepts a file, via `FIRSTLINE_RUNNER_TOKEN_FILE`. See [runners](runners.md).

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_RUNNER_URL` | | Your Firstline's address. |
| `FIRSTLINE_RUNNER_TOKEN` | | Enrolment token from the console. Needed once. |
| `FIRSTLINE_RUNNER_DATA` | `/data` | Holds the runner's key and state. |
| `FIRSTLINE_RUNNER_CONFIG` | | YAML file saying what's allowed on this host. |
| `FIRSTLINE_RUNNER_DOCKER_SOCKET` | found under the host root | Path of the Docker socket, for rootless Docker or Podman. |
| `FIRSTLINE_RUNNER_ALLOW_HTTP` | `false` | Let the runner connect without TLS. Everything it sends can then be read on the network in between. |
| `FIRSTLINE_RUNNER_HOST_ROOT` | `/` | Where the host's filesystem is mounted, when the runner is in a container. |

## Relay

Only the publisher of the iPhone app needs to [run a relay](relay.md). The command `firstline relay` needs its own HTTPS address. It uses neither a database nor `FIRSTLINE_PUBLIC_URL`. Each setting can come from a file, as with the server.

| Variable | Default | What it does |
| --- | --- | --- |
| `FIRSTLINE_RELAY_URL` | | The address where phones and servers reach it, such as `https://push.example.com`, with no path. It's part of every address it gives out. |
| `FIRSTLINE_RELAY_SECRET` | | Seals those addresses. At least 32 characters. With another one, every phone has to register again. |
| `FIRSTLINE_RELAY_APP` | | The app's bundle ID. |
| `FIRSTLINE_RELAY_APPLE_TEAM` | | The ID of your team at Apple, ten characters. |
| `FIRSTLINE_RELAY_APPLE_KEY_ID` | | The ID of your key for Apple's push service, ten characters. |
| `FIRSTLINE_RELAY_APPLE_KEY` | | That key: the content of the `.p8` file. `FIRSTLINE_RELAY_APPLE_KEY_FILE` names the file. |
| `FIRSTLINE_RELAY_LISTEN` | `:8080` | Address and port to listen on. |

`FIRSTLINE_TRUSTED_PROXIES`, `FIRSTLINE_LOG_LEVEL` and `FIRSTLINE_LOG_FORMAT` work as for the server.
