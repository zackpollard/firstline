# Running a relay

Only the publisher of the iPhone app needs to run a relay. Apple takes notifications for an app from its publisher. The relay passes them on from each Firstline server to Apple. If you only run a Firstline server, you can skip this guide.

It's `firstline relay`, in the same image. It has no database and keeps nothing on disk. [apps.md](apps.md#the-relay) says how phones and servers talk to it. [Publishing the iPhone app](publish-iphone.md) goes through everything else, from the membership to TestFlight.

## What you need

- A membership in Apple's developer program, and the app's bundle ID with push notifications switched on.
- A key for Apple's push service, from **Certificates, Identifiers & Profiles → Keys**. It has to work for production, and for the sandbox as well if you install builds from Xcode. Apple lets you download the `.p8` file once.
- An address with HTTPS, such as `https://push.example.com`. It's built into the app and into the address of every phone, so choose one you'll keep.
- A machine that isn't the one your own Firstline watches, or you'd miss the page about it.

## Starting it

Put these settings in `.env` next to [relay.yaml](../deploy/compose/relay.yaml). Use your own address and the IDs from Apple. [Configuration](configuration.md#relay) lists all the settings.

```
FIRSTLINE_RELAY_URL=https://push.example.com
FIRSTLINE_RELAY_APP=com.ungodlyhoursoftware.firstline
FIRSTLINE_RELAY_APPLE_TEAM=ABCDE12345
FIRSTLINE_RELAY_APPLE_KEY_ID=ABC1234567
```

In the same folder, make a secret, copy the key you downloaded and start the relay.

```sh
mkdir -p secrets
openssl rand -hex 32 > secrets/relay_secret
cp ~/Downloads/AuthKey_ABC1234567.p8 secrets/apple_key.p8
sudo chown 10001 secrets/relay_secret secrets/apple_key.p8
sudo chmod 400 secrets/relay_secret secrets/apple_key.p8
docker compose -f relay.yaml up -d
```

Let your proxy send the whole host to port 8081. Leave the path as it is, and leave the `Authorization`, `TTL`, `Urgency` and `Content-Encoding` headers alone. Set `FIRSTLINE_TRUSTED_PROXIES`, or everybody shares one limit for registering.

**Keep a copy of `relay_secret`.** With another one, no address works any more. The next page fails. Once a phone sees the error at its next check, it registers again.

## Knowing that it works

Check `GET /healthz`. A healthy relay answers 200 with `"ok": true` and no `problem`. Here is an example of a 503 response.

```json
{ "ok": false, "version": "0.26.0", "problem": "Apple said 403 InvalidProviderToken", "since": "2026-12-24T03:00:00Z" }
```

It goes by the messages that pass, but only by those to apps from TestFlight and the App Store. Builds from Xcode use another place at Apple, the sandbox, which may not take your key. When nothing passes for an hour, it asks Apple itself, with a message for a phone that doesn't exist. So a key that was revoked is noticed before a page needs it.

- **Apple refuses the relay:** 503 at once. Check the key, its ID, the team's ID and the bundle ID. It asks again every five minutes.
- **Apple can't be reached,** or doesn't answer within 8 seconds: 503 after three minutes. It asks again every minute.

Watch that address with the Firstline you run yourself, and give yourself a second channel that isn't the iPhone app. `firstline healthcheck` asks the same in the container.

The log names a phone by the first characters of a hash, and says what Apple answered. It never has an address, a token or a message in it.

## When it's down

Firstline servers get an error, try again for half a minute, and go on with their other channels and the next step. Nobody's channel is switched off. When the relay is back, everything works as before, because there's nothing to restore.

## Limits

| What | How much |
| --- | --- |
| Messages to one phone from one server | 500 a day |
| The same, for pages and tests | 5,000 a day of their own, so what can wait never uses up what a page needs |
| Phones that register from one network | 60 an hour |

They're counted in memory and start again when the relay does.

If Apple says that a phone's token never was one, the relay remembers that for the rest of the day, in memory too, and answers for Apple. Apple hangs up on a relay that keeps asking for such phones, and that would hold up everybody's pages.

## Two of them

Run as many copies as you like behind one address, with the same settings. They don't have to know about each other, and any of them can take any message. Each counts limits for itself. To move the relay, start the new one with the same secret, change the DNS record, and stop the old one when nothing arrives there any more.

## Changing something

- **Apple's key:** make a second one at Apple, restart the relay with it, look at `/healthz`, then revoke the first.
- **The secret:** only if it got out. Whoever has it can read the phones' tokens out of addresses they know. They still can't send anything without Apple's key.
- **The address:** phones only learn it from an update of the app, so keep the old one until people have it.
- **Critical alerts:** when Apple grants the permission, the app asks people for it and registers again. Nothing changes here.
