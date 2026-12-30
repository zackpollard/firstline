# The apps

This file is the contract between Firstline, the apps for Android and iPhone, and the relay that brings pages to iPhones. When something here and the code disagree, that's a bug in one of them.

There's an [Android app](android.md) to build and install. The iPhone app is being tested. It isn't available yet.

The apps are pagers. They show a page loudly, acknowledge it, list the last ones and open the console in the browser for everything else. An app never sees a password or a session, and can't approve anything.

- [Versions](#versions)
- [How it goes together](#how-it-goes-together)
- [Pairing](#pairing)
- [Talking to the server](#talking-to-the-server): [server](#get-deviceserver), [pair](#post-devicepair), [channel](#get-devicechannel), [new address](#put-devicechannel), [unpair](#delete-devicechannel), [test](#post-devicetest)
- [What to do with an answer](#what-to-do-with-an-answer)
- [The push address](#the-push-address): [renewing it](#renewing-it), [Android](#android), [iPhone](#iphone)
- [The push message](#the-push-message)
- [Showing it](#showing-it)
- [What the phone has to allow](#what-the-phone-has-to-allow)
- [Acknowledging](#acknowledging)
- [It arrived](#it-arrived)
- [Staying paired](#staying-paired)
- [The relay](#the-relay)
- [Old and new](#old-and-new)
- [The web page](#the-web-page)
- [What the phone keeps](#what-the-phone-keeps)
- [Examples for tests](#examples-for-tests), and [with a real server](#with-a-real-server)

## Versions

This is version **1**. Old apps meet new servers and the other way round for years, so:

- Messages only ever gain fields. No field goes away, changes its type or means something else.
- Both sides ignore fields they don't know, and never fail because of one.
- `v` in a message says which version its sender speaks. It's never a reason to refuse. The server remembers the app's `v` and only uses something that an older app would misread once the app says that it can read it.
- A field that's missing counts as described with that field. A `null` counts as missing. So does a value of the wrong type, except where this file says otherwise.
- A word that the reader doesn't know, such as a new `error` or `status`, is handled as described with that field.

[Old and new](#old-and-new) goes through what that means in practice.

## How it goes together

```
             1. code (QR)
 console ─────────────────────▶ app
                                 │ 2. asks for a push address
                                 ▼
                      Google's push service, or the relay for an iPhone
                                 │ 3. address
             4. pair: code, address, keys
 Firstline ◀──────────────────── app
     │  5. page, sealed for this phone
     └──────▶ push service or relay ──────▶ app
     ▲  6. "it arrived", then "acknowledged" │
     └───────────────────────────────────────┘
```

Firstline talks to a phone by [Web Push](https://www.rfc-editor.org/rfc/rfc8030), as it does to browsers. An app is one more subscriber, and in the console it's a channel like "This device", with its own name. All that Firstline knows about the way there is an address and two keys. A different way to a phone never needs a change to the server.

## Pairing

The console shows a QR code under **Pair a phone**, on people's profile and under **On call**. The app scans it with a scanner of its own. On the phone itself, the same link can be opened with a tap, and an app takes it as pasted text too, for a phone whose camera can't be used. **Can't scan it?** shows the server and the code as text, for an app that lets people type them. It says:

```
firstline://pair?code=pair_Zm9yLXRoZS1kb2NzLW9ubHktbm90LWEtcmVhbC1vbmU&server=https%3A%2F%2Ffirstline.example.com&v=1
```

| Parameter | Meaning |
| --- | --- |
| `server` | Where Firstline is: `https://`, a host and maybe a port. No path. |
| `code` | Works once, for ten minutes. Whoever has it gets the pages of the person who showed it. |
| `v` | The version the server speaks |

Parameters are percent-encoded and come in any order, and there may be others. If one comes twice, the first counts. The scheme and `pair` may be in capital letters. So may the host of the server, which the app shows and saves in small ones.

**Reading it.** The app refuses a link in these cases, and says why:

| Case | In the examples | What the app says |
| --- | --- | --- |
| It isn't `firstline://pair` | `not_firstline` | This isn't a code from Firstline. |
| `code` or `server` is missing or empty | `incomplete` | This code isn't complete. Show a new one in Firstline. |
| `server` isn't `https://`, or has a user name, a path, a query or a fragment. A single `/` at the end is fine and is taken off. | `not_https` | Firstline has to be reachable over HTTPS. |

A debug build may also take `http://localhost`, with any port, for a server on the developer's computer. A release build may not.

**What the app does then**, in this order:

1. It shows the host name, and the port if there is one, and asks: "Get pages from **firstline.example.com**?" If the phone has this server already, the app says so, for whom, and that the new code takes its place. Nothing is sent before the person agrees. A link can come from anywhere, and an app that pairs by itself would let a stranger page this phone.
2. It asks for the permission to show notifications. Without it there's nothing to pair for, so it explains that and stops.
3. [`GET /device/server`](#get-deviceserver) for the server's push key.
4. It gets [a push address](#the-push-address) with that key, and makes a pair of keys for sealing.
5. [`POST /device/pair`](#post-devicepair) with the code, the address and the public key.
6. It saves the `key` from the answer, together with the server's address, before it does anything else. If the phone can't save anything, it finds that out before step 5, so the code isn't used up.
7. [`POST /device/test`](#post-devicetest), and waits for the test. It says "It works" when the phone could show the test, and asks whether it was loud. After 30 seconds without it, it says that nothing arrived. Either way it shows [what this phone doesn't allow yet](#what-the-phone-has-to-allow).

A phone can be paired with several servers. Each has its own push address, its own keys and its own `key`. The app knows by the address or the keys which server a message is from. With more than one, every notification says the server's host name too.

**Pairing again** with a server the phone already has, maybe for another person: the app pairs with a new push address and new keys. Once that worked, it removes the old channel with [`DELETE /device/channel`](#delete-devicechannel) and the old `key`, and on Android gives the old address back. If the server says `conflict`, because a page still waits there, it tries again at the next daily check. Without this, the phone would get both people's pages.

**When the answer gets lost.** If `POST /device/pair` ends without an answer, the code may have been used. The app tries the same request again after 2 and 5 seconds. If the server then says `code`, the app asks for a new code. It keeps its push address and its keys for that: Firstline recognises the address, gives the existing channel a new `key` and doesn't make a second one.

## Talking to the server

- Only HTTPS, except for `http://localhost` in a debug build. The app trusts the certificates the phone trusts, including those its owner installed. Android leaves those out unless an app asks for them, and people run Firstline with a certificate authority of their own. There's no way to skip the check.
- Requests and answers are JSON in UTF-8. Send `Content-Type: application/json` with a body, and `Accept: application/json` always. A request may have 16 KB. Read at most 64 KB of an answer.
- Give up after 10 seconds without an answer, and after 20 for a test, because Firstline waits for the push service itself then.
- Don't follow redirects. A redirect here is somebody's sign-in page, and counts as [no answer from Firstline](#what-to-do-with-an-answer).
- Requests marked with *key* need `Authorization: Bearer dev_…`, the `key` from pairing. The key only works for this phone's own channel. No other request may carry it.
- No cookies, and nothing that identifies the phone beyond what's here. `User-Agent` is `Firstline/1.0 (android)` or `Firstline/1.0 (ios)`, with the app's version. What the system puts there by itself names the phone's model.

All answers have `Cache-Control: no-store`. Every error has this form:

```json
{ "error": "code", "message": "This code has expired or was used already. Show a new one in Firstline." }
```

`error` is for the app, `message` is a sentence for the person, in English. An app may use words of its own for an `error` it knows.

### GET /device/server

The first thing an app asks. It needs no key.

```json
{ "v": 1, "pushKey": "BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU" }
```

`pushKey` is the server's public key for push messages ([VAPID](https://www.rfc-editor.org/rfc/rfc8292), base64url without padding, 87 characters). Push services call it the application server key. The push address belongs to it.

### POST /device/pair

```json
{
  "v": 1,
  "code": "pair_Zm9yLXRoZS1kb2NzLW9ubHktbm90LWEtcmVhbC1vbmU",
  "name": "Pixel 9",
  "platform": "android",
  "version": "1.0",
  "subscription": {
    "endpoint": "https://fcm.googleapis.com/fcm/send/abc:def",
    "keys": {
      "p256dh": "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
      "auth": "BTBZMqHH6r4Tts7J_aSIgg"
    }
  }
}
```

| Field | Meaning |
| --- | --- |
| `v` | The version the app speaks. Missing counts as 1. |
| `code` | From the link |
| `name` | What the channel is called in the console, where people can change it. The name of the phone is best. iOS only tells an app "iPhone", so the app lets people change it before it pairs. One line, cut after 64 characters. "Phone" when it's missing. |
| `platform` | `android` or `ios`. Anything else counts as unknown. |
| `version` | The app's version, cut after 32 characters |
| `subscription.endpoint` | The [push address](#the-push-address) |
| `subscription.keys.p256dh` | The phone's public key: P-256, uncompressed, 65 bytes in base64url without padding |
| `subscription.keys.auth` | 16 random bytes in base64url without padding |

**201** is the state of the channel, as below, with one more field that only this answer has:

```json
{
  "v": 1,
  "key": "dev_Zm9yLXRoZS1kb2NzLW9ubHktbm90LWEtcmVhbC1vbmU",
  "name": "Pixel 9",
  "owner": "Ada",
  "pushKey": "BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU",
  "endpointHash": "f2853964b69d37d72ed65cf8e488725f26d3f4cb6081be7ee9393fd360293075",
  "enabled": true,
  "urgentOnly": false,
  "problem": ""
}
```

Errors: 400 `invalid`, 403 `code`, 409 `conflict`, 429 `too_many`, 500 `server`. Only a 201 uses the code up. Only the newest code of a person works, and none after they've pressed **Cancel** beside it. A wrong code counts against [a limit](#limits-of-the-server).

### GET /device/channel

*Key.* How this phone's channel is.

| Field | Meaning |
| --- | --- |
| `name` | Its name in the console, which people can change there |
| `owner` | Whose pages it gets |
| `pushKey` | As in `/device/server` |
| `endpointHash` | SHA-256 of the push address Firstline sends to, in lowercase hex. The app compares it with its own. |
| `enabled` | Whether pages go out to it. Off when its owner switched it off, when Firstline did because the address was gone, or when the owner's account is disabled. |
| `urgentOnly` | Whether it's only for urgent pages |
| `problem` | Why the last message didn't go out, in English. Empty when it did. |

Errors: 401 `unpaired`, 429 `too_many`, 500 `server`.

### PUT /device/channel

*Key.* Tells the server what's new: another push address, another version of the app, or both. Leave out what stays as it is.

```json
{
  "v": 1,
  "platform": "android",
  "version": "1.1",
  "subscription": {
    "endpoint": "https://fcm.googleapis.com/fcm/send/ghi:jkl",
    "keys": {
      "p256dh": "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
      "auth": "BTBZMqHH6r4Tts7J_aSIgg"
    }
  }
}
```

**200** is the state, as in `GET`. It works while a page is waiting, too. A new address switches the channel on again if Firstline had switched it off because the old one was gone. If its owner switched it off, before that or after, it stays off.

The two keys may stay the same or change with the address. The app has to be able to open messages sealed for the old ones for another hour, because a message can be on its way.

Errors: 400 `invalid`, 401 `unpaired`, 409 `conflict`, 429 `too_many`, 500 `server`.

**Which addresses Firstline takes,** here and when pairing. They begin with `https://`, or it's `invalid`. Only a Firstline that has no HTTPS itself, on a developer's computer, takes others. It never sends to an address on a private network, unless the host is in its [`FIRSTLINE_OUTBOUND_ALLOW`](configuration.md). `problem` says so then. That goes for an admin's phone too, because whoever has the phone's key could otherwise reach into the network Firstline is in.

### DELETE /device/channel

*Key.* Removes the channel in Firstline. **200** with `{}`. After that the app forgets this server. On Android it also gives its push address back.

Errors: 401 `unpaired`, 409 `conflict` while a page that went to this phone is waiting, 429 `too_many`, 500 `server`.

After a 401 there's nothing left to remove, so the app forgets the server as after a 200. If the server can't be reached, the app offers to forget it anyway, and says that the phone also has to be removed in Firstline. Both apps keep `key` and ask the server to remove the channel once a day until it confirms. On Android the app gives back its push address, and Firstline notices with the next message that it's gone. On an iPhone all servers share the phone's token, so there's nothing to give back. The iPhone app recognises what still comes from there and shows it [without a sound](#showing-it).

### POST /device/test

*Key, no body.* Sends a test to this phone. **200** with the state means that the push service took it. Whether it arrives, the phone sees for itself. A test is a [push message](#the-push-message) with both `final: true` and `loud: true`. A quiet update from the same server never counts as a test. People can also send one from the console, now or two hours ahead. The app shows it like any other.

Errors: 401 `unpaired`, 429 `too_many`, 500 `server`, 502 `push` when it couldn't be sent. `message` says why.

### Limits of the server

| What | How much | Then |
| --- | --- | --- |
| Codes and keys that don't exist | 30 a minute for each network, together | 429 `too_many`, `Retry-After: 60`. A phone with a good key isn't affected. |
| Tests | 10 a minute for each phone | the same |
| New push addresses | 20 an hour for each phone | 429 `too_many`, `Retry-After: 3600` |

## What to do with an answer

The table goes from top to bottom, and the first row that fits counts. "In the examples" is the word in `apps/contract/answers.json`.

An answer is **from Firstline** when it has the right form: a good answer (2xx) is a JSON object with the fields that this file promises, and an error is a JSON object where both `error` and `message` are text, `error` not empty. Anything else comes from something in between, such as a proxy whose Firstline is restarting, or a sign-in page. It says nothing about the page or the pairing, whatever its status is. An app that forgot its server over a proxy's 401 would be a pager that's off.

These fields a good answer can't do without: `pushKey` from `/device/server`, `pushKey`, `endpointHash` and `enabled` for the state of a channel, `key` as well after pairing, and `status` for an acknowledgement. To `DELETE` it only has to be an object. Everything else counts as empty or false when it's missing.

| Answer | In the examples | What the app does |
| --- | --- | --- |
| None, or not from Firstline | `again` | Keeps everything as it is and tries again. |
| 2xx to an acknowledgement | `acknowledged`, `waiting` | See [Acknowledging](#acknowledging). |
| The state of the channel (2xx to `/device/channel`, `/device/pair` or `/device/test`), where `problem` isn't empty, `pushKey` isn't the one the push address was made with, or `endpointHash` isn't that of the app's address | `renew` | [Renews the push address](#renewing-it), at most once an hour. |
| The same, but `enabled` is false | `off` | Shows that this phone is switched off in Firstline, and that it gets no pages. Changes nothing. |
| Any other 2xx | `go_on` | Goes on. |
| `unpaired` | `unpaired` | Stops using this server: gives the push address back, deletes the keys and the `key`, and tells the person with a notification that this phone no longer gets pages from there. |
| `ended` | `ended` | See [Acknowledging](#acknowledging). |
| `push` | `show` | Shows `message`, and asks `GET /device/channel` right after: the address may be gone, and the next test should find one that works. |
| 429, any 5xx, and 409 to anything but `DELETE` | `again` | Tries again, after `Retry-After` seconds if the answer has it. |
| Any other error, also one with an `error` that the app doesn't know | `show` | Shows `message` and stops trying. If nobody is looking, it only writes it down in the app. |

**Trying again.** While somebody looks at the app, it tries again after 2 and 5 seconds, then shows `message`, or "Firstline doesn't answer" if there is none, with a button to try again. In the background it tries again after 1, 5, 15 and 60 minutes, then with the next [daily check](#staying-paired). Acknowledging and "it arrived" have times of their own.

"It arrived" has a table of its own, [below](#it-arrived).

## The push address

A push address is a web push subscription: an `https://` address that takes messages for this phone, bound to one server's `pushKey`. It can change at any time. The app then sends the new one with [`PUT /device/channel`](#put-devicechannel). Firstline doesn't look at what kind of address it is.

Firstline signs each message with its push key, by RFC 8292, and seals it for the phone by [RFC 8291](https://www.rfc-editor.org/rfc/rfc8291). So whoever learns the address can't send to it, and whoever carries the message can't read it.

### Renewing it

- If only `endpointHash` is different, the address is fine and Firstline has another one. The app sends the one it has.
- Otherwise it gets a new address with the `pushKey` from the answer, and sends that. The old one stays for another hour, because a message can be on its way to it. Then the Android app gives it back. On an iPhone there's nothing to give back.
- What the `PUT` answers doesn't start this again before the hour is over.

If no new address can be had, the app keeps the old one and tries again as [above](#what-to-do-with-an-answer), even if the server itself is fine. It says so where people see it, because pages may not arrive until then. One server that doesn't answer doesn't keep the others from getting their new address.

### Android

The app uses [UnifiedPush](https://unifiedpush.org), which is made for this: `org.unifiedpush.android:connector` in the app, and `org.unifiedpush.android:embedded-fcm-distributor` for phones without another UnifiedPush app. Both are open source, and neither needs a Firebase project.

- By default, the address comes from Google Play services on the phone. It looks like `https://fcm.googleapis.com/fcm/send/…`, or `/wp/…`.
- Somebody who has a UnifiedPush app such as ntfy can choose that instead. Then no page goes through Google, and the app works on a phone without Play services.
- One registration for each server, with that server's `pushKey` as the VAPID key. Its `instance` is a new random name each time, and never the server's. Each `instance` has an address and keys of its own, so a new one can stand beside the old one while the phone [renews its address](#renewing-it) or is [paired again](#pairing). Unregistering an `instance` gives its address back and deletes its keys.
- `onNewEndpoint` brings a new address at any time, also for a registration that exists: send it. `onUnregistered` means that it's gone: register again, then send the new one. `onRegistrationFailed` with `NETWORK` or `INTERNAL_ERROR`: try again. With `ACTION_REQUIRED`: the person has to do something in the other app, or this phone has neither Play services nor such an app and needs one. With `VAPID_REQUIRED`: the key was left out. `onTempUnavailable` means that the other app has no connection just now: say so in the app until the next `onNewEndpoint`.
- The connector makes the two keys and unseals the message, or the app does it itself. When the connector couldn't, `decrypted` is false, and that's [a message that can't be read](#the-push-message). Both follow the same standard, and `apps/contract/sealed.json` is for either.
- Google drops an address that wasn't used for 270 days. The [daily check](#staying-paired) registers again when the last registration is older than 30 days. That keeps an address in use, or brings a new one.

Checked on 24 December 2026, at Google's own pages: Google now calls registration tokens deprecated and [wants apps to move to installation IDs](https://firebase.google.com/docs/cloud-messaging/migrate/tokens-to-fids). It gives no end date for tokens, accepts both, and lists neither web push nor registering with a VAPID key among what ends. Chrome uses the same addresses for the web. The embedded distributor talks to Play services itself and has none of Google's code in it. So the direct way stays. If Google closes it, a UnifiedPush app still works, without a change here or on the server.

### iPhone

Only the developer of an app can send through Apple, so the address is one at [the relay](#the-relay).

- The app asks iOS for its device token at every start (`registerForRemoteNotifications`). It sends the token to the relay with the server's `pushKey`, and gets the address back.
- One address for each server, all with the same token.
- It registers again, and sends the new address to the server, when the token changes, when `pushKey` changes, when the permission for critical alerts changes, and when the app comes with another relay than before.
- The app makes the two keys for each server itself: a P-256 key for ECDH and 16 random bytes. They're in the keychain, in the group that the app shares with its notification service extension, readable after the first unlock (`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`). With a stricter setting, a page at night could only be shown without its text.
- The address of the relay is part of the app, in one place. Somebody who builds the app for themselves puts their own there.

## The push message

The body of the push is one record of [RFC 8188](https://www.rfc-editor.org/rfc/rfc8188) (`aes128gcm`), sealed by RFC 8291. Unsealed, and without its padding, it's this JSON:

```json
{
  "v": 1,
  "title": "Photos is down",
  "body": "Photos is marked critical and has been down for 13 minutes.",
  "url": "https://firstline.example.com/app/incidents/9",
  "ackUrl": "https://firstline.example.com/ack/abc",
  "arrivedUrl": "https://firstline.example.com/ack/abc/arrived",
  "sentAt": "2026-12-24T03:00:00Z",
  "urgent": true,
  "loud": true,
  "final": false
}
```

| Field | Meaning | When it's missing |
| --- | --- | --- |
| `title` | One line | The message counts as unreadable. |
| `body` | More, maybe on several lines. Plain text, never Markdown or HTML. | Empty |
| `url` | Opens the incident in the console. When an action waits for approval, it ends in `#` and the place of that action on the page. Empty when there's no incident. | Open the server's address. |
| `ackUrl` | [Acknowledges](#acknowledging) the page. Anyone who has it can do that, so it's as secret as the message. | Nothing to acknowledge, so no button. |
| `arrivedUrl` | Where to say that [it arrived](#it-arrived) | Say nothing. |
| `sentAt` | When Firstline sent it, by its own clock, in UTC (RFC 3339) | Use the time it arrived. |
| `urgent` | Whether it goes out whatever hours people have set. Only something to show: how loud it is, `loud` says. | False |
| `loud` | Whether it has to be heard, through silent mode if the phone allows it | **True** |
| `final` | Nobody has to respond, as with a test | False |

The last three are independent of each other. This is what Firstline sends today:

| | `urgent` | `loud` | `final` | `ackUrl` | `url` |
| --- | --- | --- | --- | --- | --- |
| An urgent page | true | true | false | yes | yes |
| Any other page, to somebody who may be asleep | false | true | false | yes | yes |
| Any other page, within the hours that somebody chose for them | false | false | false | yes | yes |
| A test | true | true | true | no | no |
| A word about somebody's own phone, for example that the sign-in in its browser ends soon | false | false | true | no | no |

The app goes by the fields and never by the kind, because there will be others.

The three addresses count as missing unless they begin with `https://` (or `http://localhost` in a debug build). `sentAt` counts as missing when it isn't a time.

**A test** looks like this:

```json
{
  "v": 1,
  "title": "Firstline test",
  "body": "An urgent page comes like this, just as loud. If your phone stayed quiet, the list of your channels in Firstline says what to change.",
  "url": "",
  "arrivedUrl": "https://firstline.example.com/ack/test.chn_1.abc.xyz/arrived",
  "sentAt": "2026-12-24T03:00:00Z",
  "urgent": true,
  "loud": true,
  "final": true
}
```

**A message that can't be read** (it can't be unsealed, isn't a JSON object, or has no `title`) is still shown, and loudly: "Firstline needs you", "Open it to see why.". Something woke the phone, and it's better to look once for nothing. It has no buttons and opens the app's list. `messages.json` has examples of all this.

**Size and life**

- Firstline fills every message up to **2,800 bytes** sealed, so its length says nothing. That holds up to 2,697 bytes of JSON. If a page is longer, only `body` is cut, and says at its end that it was.
- An app takes up to **4,096 bytes** sealed, which is the most that push services do. A later Firstline may use that where it fits.
- Push services keep a message for an hour (`TTL: 3600`). A phone that was off longer never gets it.
- `Urgency: high` goes with every page, a quieter one too, and with a test. That's what wakes an Android phone in deep sleep, and what the relay goes by. Only a message that's `final` and not `loud` goes without it, and may wait until the phone is next used.

**What Firstline does when it can't send.** After 408, 425, 429, a 5xx or no answer it tries three more times, 5, 10 and 20 seconds apart, or later if `Retry-After` says so. Other errors aren't tried again. A 410 switches the channel off, with a `problem` that the app sees at its next check. So does a 404, but only from the push services of Google, Mozilla, Apple and Microsoft: elsewhere a 404 is also what a proxy says while a relay restarts. In every case the person's other channels go out at the same time as always, and the next step follows.

## Showing it

These rules are in the contract because the server counts on them.

- **Loud** means the loudest the phone allows: on Android the alarm volume, through Do Not Disturb if the person allowed that. On the iPhone it means a critical alert if Apple and the person allow it. Otherwise the notification is time-sensitive. Not loud means a normal notification with the normal sound. On Android those are two categories of the app, so that people can set each by itself.
- **How long it sounds.** On Android a loud page repeats its sound until somebody acknowledges, opens or removes it, and for two minutes at most. The phone doesn't hear by itself that somebody else has acknowledged, so while it sounds, the app asks `GET ackUrl` every 15 seconds and stops when the page is acknowledged or ended. On the iPhone a sound plays once. So does everything that's `final`.
- **The same message twice.** A push service can deliver a message more than once. The same `ackUrl`, or without one the same `arrivedUrl`, is the same message: show it once, and report it once. Every message has an `arrivedUrl` of its own, tests too. One with neither is always shown. On the iPhone the extension can't leave a message out, so it hands over the second one without a sound.
- **The same incident again.** A newer message with the same `url` from the same server, compared without what comes after `#`, replaces the older notification, and is as loud as it says. Firstline repeats a page that nobody acknowledges, and each repeat has an `ackUrl` of its own. Without a `url`, a message replaces nothing.
- **An older one that comes later.** Push services don't keep the order. `sentAt` says which is newer, not when it arrived. If a newer message about the incident is there already, the older one only goes into the list: it makes no sound, and the newer one keeps its place and its sound. It's reported like any other. Two with the same `sentAt` replace each other as they come. On the iPhone the extension hands the older one over without a sound, and the app takes it away when it runs.
- **An old message.** If `sentAt` is more than two minutes ago, the page may be long over. The app asks `GET ackUrl` first, for at most 5 seconds. If the page is acknowledged or ended, it's shown quietly, with what became of it. In every other case, also without an answer, it's as loud as it says. If the phone's clock is wrong, all this costs is one request.
- **Text is text.** A title or body never becomes a link, an image or markup. Control characters are left out, except line breaks in the body, and so are the marks that turn the direction of text around. Alerts can contain anything.
- **The buttons.** *Acknowledge* when there's an `ackUrl`. It works on the lock screen without unlocking. *Open*, or a tap, opens `url` in the browser, never in a web view, because the browser has the session and the passkeys. The phone has to be unlocked for that. Nothing is approved in the app, so there's no button for it, even if a page asks for an approval.
- **The list** in the app keeps what arrived in the last 30 days, up to 100 messages, with the time of `sentAt`. If more arrive, a page stays while it sounds or the phone is trying to acknowledge it. If a message arrived more than a minute after that, it shows both times: that's how people see in the morning that their phone slept through a test. When the list opens, the app asks `GET ackUrl` for the pages of the last day that it doesn't know to be over, and shows *Acknowledge* beside those that still wait. A message that couldn't be read is there as "Firstline needs you", with "Something came that this phone couldn't read. Open Firstline to see whether it needs you."
- **After a restart,** until the phone is unlocked for the first time, an Android app doesn't run. Nothing arrives and nothing is reported, so the next step comes early. The app needn't do anything about that. An iPhone shows the fixed text, because the keys can't be read yet. The sealed message stays with the notification, so once the phone is unlocked, the app opens it from there and puts it into the list.
- **When nothing can be saved,** because the storage is full or the key store fails, a page is still shown, sounds and can be acknowledged. An Android app keeps it in memory, tries to save it again with every change, and says that this phone can't save anything. An iPhone app opens it from the notification.

**On the iPhone** the notification service extension does this. What Apple brings has [a fixed text](#what-apple-gets), and the extension replaces it.

- It tries the keys of each paired server until one opens the message. If none does, it puts "Firstline needs you" and "Open it to see why." there itself, whatever text came with it. So nobody but a paired server can put words on the screen this way.
- It sets the category with the *Acknowledge* button when there's an `ackUrl`, and groups notifications about the same incident. The thread ID is a hash of the pairing ID and the incident address without the part from `#` on.
- When `loud` is false it sets the interruption level to active and the sound to the default one. The relay can't tell, and [marks every page as loud](#what-apple-gets). The extension lets a loud message sound unless the page is over, a newer one arrived first or this one already came.
- It writes the message into the list, which is in a container that it shares with the app.
- What it leaves in the notification for the app is the name of the page in the list and the sealed message, and the app takes nothing else from there. A notification that iOS shows without the extension has whatever the relay put there. So the app never opens or calls an address from a notification, only one from a message that a paired server sealed.
- A message from a server that somebody [forgot](#delete-devicechannel) comes without a sound and stays out of the list. It says that the phone has to be deleted in Firstline to stop them.
- iOS gives it about 30 seconds and little memory. It hands over the content after 8 at the latest, whatever else is unfinished, and in `serviceExtensionTimeWillExpire` with what it has.
- It can't remove an older notification reliably. The app does that when it runs, going by the same thread ID: a server can't take away the pages of another one.

## What the phone has to allow

A phone doesn't say that it would keep a page quiet. So the app looks for that whenever it opens, after pairing, and once a day. It shows what's in the way at the top, each with what it means and a button that leads to the setting. The server counts on this: the console tells people to open the app for it.

| Where | What has to be so | Otherwise |
| --- | --- | --- |
| Both | Notifications are allowed, for the app and for both categories of messages | Nothing is seen |
| Android | The app has access to Do Not Disturb, and the category for loud pages may go through it | A page is quiet during Do Not Disturb |
| Android | Do Not Disturb lets alarms sound (`PRIORITY_CATEGORY_ALARMS`). The app can only look it up with that access. | A page shows during Do Not Disturb, but makes no sound |
| Android | The volume of alarms isn't zero | A page makes no sound |
| Android | [**Pause app activity if unused**](https://developer.android.com/topic/performance/app-hibernation) is off (`getUnusedAppRestrictionsStatus`). A pager is an app that nobody opens for months. | After a few months, Android takes the permission for notifications away and brings no messages any more |
| Android | The app's battery use isn't **Restricted** (`isBackgroundRestricted`) | A page can come late or not at all |
| Android | Something brings the messages. If that's another app than Play services, Android lets it work in deep sleep (`isIgnoringBatteryOptimizations`). | Without one, no page comes. If it has to sleep, a page can come late or not at all. |
| Android | The app can save what it has to remember | After a restart it knows neither its pages nor maybe its pairing |
| iPhone | Sounds, the lock screen and time-sensitive notifications are on | A page is easy to miss, and a Focus holds it back |
| iPhone | Critical alerts are allowed, once the app may ask for them | A silent iPhone stays silent |

What an app can't look up, it says in words: a Focus that doesn't let it through, or a battery saver of the phone's maker. If notifications are off, that's a warning nobody can overlook, because this phone is no pager then. The rest can be put aside, and comes back when the setting changes. None of this goes to the server.

## Acknowledging

`POST` to `ackUrl`, without a body, a key or anything else but `Accept: application/json`. Without that header the answer is a web page for people.

**200**

```json
{
  "v": 1,
  "status": "acknowledged",
  "by": "Ada",
  "title": "Photos is down",
  "url": "https://firstline.example.com/app/incidents/1"
}
```

`by` can be somebody else, who was faster. When it's missing, the app only says "Acknowledged". Doing it twice is fine, and the answer is the same.

`GET ackUrl` acknowledges nothing and says how things are: the same answer, or this one without `by`:

```json
{ "v": 1, "status": "waiting", "title": "Photos is down", "url": "https://firstline.example.com/app/incidents/1" }
```

A `status` that the app doesn't know counts as `waiting`.

| Answer | What the app does |
| --- | --- |
| 200 `acknowledged` | Shows "Acknowledged by Ada", stops the sound, and removes every notification about [the same incident](#showing-it) |
| 200 `waiting`, to a `GET` | Leaves everything as it is |
| 200 `waiting`, to a `POST` | Doesn't happen today. Tries again. |
| 410 `ended` | The incident was resolved or merged into another, or a newer page replaced this one. Removes this notification, stops its sound and shows `message`. A newer message with the same `url` stays. |
| 404 `unknown` | This address never was one, or the person's account is disabled. Shows `message` with a button that opens `url`. The page isn't acknowledged. |
| 429, 5xx, none, or [not from Firstline](#what-to-do-with-an-answer) | Tries again |

**Trying again.** The person pressed a button and put the phone away, so this matters more than anything else the app does.

- At once, then after 2, 5, 10, 20 and 30 seconds, then every 30 seconds, for 10 minutes. 10 seconds for each try. When the network comes back, at once.
- It never says "Acknowledged" before a 200 says so. Until then it's "Acknowledging…", and after 15 seconds "Not acknowledged yet: no connection to Firstline".
- When it gives up, it says so with a loud notification: "Not acknowledged. Firstline can't be reached, and goes on paging." It offers to try again and to open `url`.
- After that it stops, on the screen too: the list says "Not acknowledged" and has the button again. Nothing may look as if somebody were still trying when nobody is, even if the system stopped the tries.
- The system may stop the app before that. On the iPhone, schedule that notification before the first try and withdraw it after a 200 or 410, and send with a background `URLSession`. On Android, use expedited work that waits for a network.

## It arrived

As soon as it has shown a message, the app sends `POST` to its `arrivedUrl`, without a body or a key. **204** is the answer, however often it's sent.

What Firstline does with it: once a phone has reported for the first time, Firstline counts on it. If a page went out to it and no phone or browser in that step of the escalation has reported after a minute, the next step begins right then, and not after its usual wait. It only ever makes Firstline page the next person sooner, and never uses up the rounds of the policy faster. A phone that never reports, for example because it can't reach the server from outside, is treated as before. The console shows when something last arrived.

- Report what the person can notice, and nothing else. If notifications are off, for the app or for the category the page was shown in, don't report. Then the next step comes sooner, which is what should happen.
- Report every message with an `arrivedUrl`, tests too, and each only once it's on the screen. On the iPhone the extension reports right before it hands over the content, and waits for the answer 3 seconds at most.
- Reporting doesn't mean that anybody saw it. It never acknowledges.
- Show the page first. Nothing about the report may hold it up, and nothing about it is shown to the person.

| Answer | In the examples | What the app does |
| --- | --- | --- |
| 204 | `go_on` | Done |
| Any 4xx but 429 | `stop` | Stops. An error here is plain text, not JSON. |
| Anything else, or none | `again` | Tries again after 2, 5, 10 and 20 seconds, then stops. A minute after the page it's of no use. |

## Staying paired

Once a day in the background as far as the phone lets it, and whenever the app opens, but not more often than every 15 minutes, the app asks [`GET /device/channel`](#get-devicechannel) of each server, and does what [the table](#what-to-do-with-an-answer) says. That's how it finds out that Firstline sends to an old address, or that somebody removed the phone. After an update it sends its new `version` and `v` with `PUT /device/channel`.

If the check hasn't worked for three days, the app says when it last did, in the app and not with a notification. Pages can still arrive then: they don't need the phone to reach the server.

**When the server moves.** A Firstline with a new address says so by itself, because the links in its messages change. When an `arrivedUrl` has another origin than the server's address, the app asks `GET /device/channel` there with its key. If the answer is a 200 from Firstline, that's the server's address from now on. Only the server can have sealed that message, so this gives the key to nobody else.

**When the app was reinstalled**, or the phone replaced, the keys are gone. It has to be paired again. The old channel in Firstline switches itself off when the push service says that its address is gone, and its owner deletes it.

## The relay

Apple only takes notifications from the developer of an app. The relay is a small server, run by whoever publishes the iPhone app, that stands between any number of Firstline servers and Apple. [Running a relay](relay.md) is for that person.

It keeps no list of phones. The address it gives a phone holds the phone's token and the server's key, sealed with the relay's own secret. To a Firstline server it's one more push service.

The relay sees which server sends to which phone, when it sends and whether the message can wait. It can't read the message.

### POST /register

From the app to the relay. No key.

```json
{
  "v": 1,
  "token": "ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34",
  "key": "BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU",
  "critical": false,
  "sandbox": false
}
```

| Field | Meaning |
| --- | --- |
| `token` | The device token from iOS in hexadecimal. Don't count on its length: the relay takes 8 to 256 bytes. |
| `key` | `pushKey` of the server that may use the address. No other can. |
| `critical` | Whether this phone allows critical alerts: `criticalAlertSetting` is `enabled`. False when it's missing. |
| `sandbox` | True for a build installed from Xcode, whose token is from Apple's sandbox. False for TestFlight and the App Store. |

**201**

```json
{ "v": 1, "endpoint": "https://push.example.com/p/v1.Zm9yLXRoZS1kb2NzLW9ubHk" }
```

`endpoint` goes into `subscription.endpoint`. It's a few hundred characters long, and each registration gives another one. The old ones keep working for as long as the token does.

| Error | When | What the app does |
| --- | --- | --- |
| 400 `invalid` | The token or the key isn't one | Shows `message` |
| 429 `too_many` | More than 60 an hour from one network | Tries again after `Retry-After` seconds |
| 500 `server`, any other 5xx, none, or not from the relay | | Tries again, as with the server |

Without a relay there's no pairing, and the app says that the relay can't be reached and not that Firstline can't.

### POST /p/{address}

From Firstline to the relay: a web push by RFC 8030, with `TTL`, `Content-Encoding: aes128gcm` and `Authorization: vapid …`. The app never calls it.

| Answer | When | What Firstline does |
| --- | --- | --- |
| 201 | Apple took it | Waits for "it arrived" |
| 400 `invalid` | No TTL, or not sealed | Gives up this message |
| 403 `address` | The address isn't from this relay, or its secret has changed | Gives up this message. The app sees a `problem` and registers again. |
| 403 `signature` | Another server, a signature for another relay, one that has expired or is valid for longer than a day | Gives up this message |
| 403 `app` | The token belongs to another app than the relay's | Gives up this message |
| 410 `gone` | The app was removed, or the token is no longer good. For a token that Apple called wrong, the relay says so by itself for the rest of the day. | Switches the channel off until the app comes back with a new address |
| 413 `too_large` | More than Apple takes: 4,096 bytes with everything around it, so about 2,900 sealed | Gives up this message |
| 429 `too_many` | Over the limit for the day, or Apple says it's too much for this phone. With `Retry-After`. | Tries again |
| 502 `relay` | Apple refuses the relay itself, for example because its key was revoked | Tries again, then the next channel |
| 503 `apple` | Apple has trouble or doesn't answer within 8 seconds | Tries again, then the next channel |

A relay with the wrong secret answers 403. That leaves the channels on.

**Limits.** 500 messages a day to one phone from one server, and 5,000 more with `Urgency: high`. The two are counted apart, so nothing that can wait uses up what a page needs. A new address for the same phone doesn't start the count again.

### What Apple gets

```json
{
  "aps": {
    "alert": { "title": "Firstline needs you", "body": "Open it to see why." },
    "mutable-content": 1,
    "interruption-level": "critical",
    "sound": { "critical": 1, "name": "page.caf", "volume": 1 }
  },
  "firstline": { "v": 1, "sealed": "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27…" }
}
```

- `sealed` is the message in base64url without padding.
- `alert` is what the phone shows when the extension can't run or can't unseal it, for example before the first unlock after a restart.
- It's `critical` when the message has `Urgency: high` and the phone registered with `critical: true`. Otherwise `interruption-level` is `time-sensitive` and `sound` is `"page.caf"`. A page that isn't `loud` has that urgency too, or it could come too late. So if the phone can't unseal it, it's loud, and otherwise the extension makes it quieter.
- The app has a sound with the name `page.caf` in its bundle, shorter than 30 seconds. Without it, iOS plays the default one.
- Priority 10, push type `alert`, no collapse ID. It expires with the message's TTL.
- Apple keeps only the newest notification for a phone that's off. The app doesn't count on having seen every one.

**Critical alerts** need an entitlement from Apple. Until then the app uses time-sensitive notifications. When Apple grants it, the app gets the entitlement and asks people for the permission. It then registers with `critical: true`, and nothing changes on the relay or the server. Until then the app says that a silent iPhone stays silent, and how to let time-sensitive notifications through a Focus.

## Old and new

| | What happens |
| --- | --- |
| A new server sends a field the app doesn't know | The app ignores it. |
| A new server has a new kind of message | It has a `title` and a `body`, so the app shows it. If only a new app could make sense of it, the server looks at the app's `v` first. |
| A new server answers with a new `error` | The app goes by the status and shows `message`. |
| A new server has a new `status` for a page | The app takes it as `waiting`: it's never shown as acknowledged by mistake. |
| An old server leaves out a field | The app does what the tables say for a missing one. Without `loud`, a page is loud. |
| An old server doesn't know an address, and answers 404 | It isn't Firstline's form of an error, so it's `again`. A new app that uses something new asks `GET /device/server` for `v` first. |
| A server from before the app | It can't show a code, so no app ever meets it. Such a version doesn't start with a newer database, so going back to it means a backup from before the update, and that doesn't know this phone. Its answers aren't Firstline's form for apps, so all of them are `again`, and the app keeps the pairing. Once Firstline is updated again, it says `unpaired`, and the phone has to be paired again. |
| A new app sends a field the server doesn't know | The server ignores it. |
| A new app sends a `platform` the server doesn't know | The channel works, and the console doesn't name the platform. |
| A relay that's older or newer than the app or the server | The same rules. Unknown fields are ignored, and a payload always has `firstline.sealed`. |

## The web page

The console in a browser is a subscriber too. Its service worker reads the same message, and says that it arrived: at once, then after 2 and 10 seconds. It was there before the apps, so some things are different:

- It's added in the browser and has no `key`. It can't move its own address.
- Its silence only counts when the browser is on a phone, which Firstline takes from the `User-Agent` of the report: it has `Mobile` in it. A computer is off at night, and a page would go on to the next person after a minute every time. An app always counts, whatever it calls itself.
- *Acknowledge* goes by the same answers, but only tries for 7 seconds. After that a browser wouldn't let it open the page behind the link, which is what's left then.
- A browser wants a notification for every message. So if an older page comes after a newer one about the same incident, and the newer one is still on the screen, the worker shows the newer one again, without a sound.
- `loud` keeps the notification on the screen until somebody touches it. No web page can sound through silent mode. An old message is shown as loud as it says, without asking first.
- Relative addresses in a message are fine for it. Firstline doesn't send any.

**On an iPhone and in Safari** Firstline uses the [declarative form](https://webkit.org/blog/16535/meet-declarative-web-push/), which Safari can show by itself when the service worker doesn't run:

```json
{
  "web_push": 8030,
  "mutable": true,
  "notification": {
    "title": "Photos is down",
    "body": "Photos is marked critical and has been down for 13 minutes.",
    "navigate": "https://firstline.example.com/app/incidents/9",
    "data": {
      "v": 1,
      "url": "https://firstline.example.com/app/incidents/9",
      "ackUrl": "https://firstline.example.com/ack/abc",
      "arrivedUrl": "https://firstline.example.com/ack/abc/arrived",
      "sentAt": "2026-12-24T03:00:00Z",
      "urgent": true,
      "loud": true,
      "final": false
    }
  }
}
```

It only goes to addresses at `push.apple.com`, and only once that browser has reported that something arrived. A service worker from an older Firstline can't read it, and doesn't report either. No app ever gets it: an iPhone app has its address at the relay.

## What the phone keeps

For each server: its address, the push address, the two keys, `key`, the owner's and the channel's name, and the last messages. The keys and `key` are in the Android Keystore or the iPhone's keychain, or in a file sealed with a key from there. None of it goes into a backup, because a second phone with the same keys would be a pager that nobody knows about. Nothing of it is logged.

A phone that's lost can show the pages it got and acknowledge those that still wait. It can also read new ones, until somebody deletes its channel in the console. The app can't open the console, approve anything or see another page. A browser on that phone can while it's signed in. [Security](security.md#the-apps-and-the-relay) has the whole picture.

Each app has its own ID. The iPhone app sets it in [Firstline.xcconfig](../apps/ios/Firstline.xcconfig). The link's scheme stays `firstline` whatever the ID is.

## Examples for tests

[`apps/contract`](../apps/contract) has examples as JSON. The tests of the server, the relay and both apps read the same files. A change to one side that breaks the contract fails there.

| File | What's in it | What a test checks |
| --- | --- | --- |
| `pairing-links.json` | List of `name`, `link`, and either `server` and `code` or `error` | Reading the link gives the same `server` and `code`, or that error |
| `messages.json` | List of `name`, `text` (what was unsealed) and `shows` | Reading `text` gives `shows`. `null` there means missing. An unreadable one gives the fixed text, loud. |
| `sealed.json` | List of `name`, the phone's keys as `private` (32 bytes), `public` and `auth`, the body of a push as `sealed`, and `text`. All binary values are base64url without padding. | Unsealing gives `text`, or fails when `text` is `null`. The first is the example of RFC 8291. |
| `answers.json` | `phone` with the `endpoint` and `pushKey` this phone has, and `answers`: `name`, `request`, `status`, `body` (JSON) or `text` (anything else), and `does` | What the app decides to do is `does`, a word from the tables above. Those whose name begins with "not from" are only for the apps. |
| `relay.json` | `answers`, the same with what the app `sends`, and `notifications`: `critical`, the `payload` that Apple brings, the phone's keys and `text` | The app builds `sends`, decides on `does`, and gets `text` out of `payload` |
| `words.json` | What both apps say in the same place, by name. `{server}`, `{name}`, `{time}`, `{length}` and `{number}` stand for what the app puts there. | The app says it in the same words. This one isn't for the server, and its texts may change if both apps do. |

Kotlin reads them from `../contract` relative to `apps/android`, Swift from `../contract` relative to `apps/ios`. New examples are added at the end. An old one is never changed to suit new code.

### With a real server

For an iPhone, follow [Publishing the iPhone app](publish-iphone.md#6-build-it-and-try-it-on-your-phone). You need a real phone and a relay.

For Android, start Firstline on your computer. It's at `http://localhost:8080` by default, which a debug build takes. `adb reverse tcp:8080 tcp:8080` makes that address work on an Android phone or emulator that's connected to it. Show a code under **Pair a phone**, copy the link instead of scanning it, and open it there:

```sh
adb shell "am start -a android.intent.action.VIEW -d 'firstline://pair?code=…&server=http%3A%2F%2Flocalhost%3A8080&v=1'"
```

Pages go out through Google's or Apple's real push service. An emulator needs Play services for that, or a UnifiedPush app. **Send a test** and a test incident with **Page someone** bring every kind of page but the one that isn't loud. For that, set hours in your profile that include now and leave some of the week free, and page without **Urgent**.
