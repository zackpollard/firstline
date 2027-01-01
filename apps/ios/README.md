# The iPhone app

A pager for Firstline: it shows pages loudly, acknowledges them, and lists the last ones. What it says to a server and to the relay is in [docs/apps.md](../../docs/apps.md).

The iPhone app is being tested. It isn't available yet. [Publishing the iPhone app](../../docs/publish-iphone.md) has the steps, from the membership to a paired phone.

| Folder | What's in it |
| --- | --- |
| `Kit` | Everything that isn't a screen: the contract, unsealing, pairing, storage, texts and colours. A Swift package that also runs on Linux. |
| `App` | The screens, notifications and what runs in the background |
| `Extension` | iOS starts it for every push. It unseals the page before anything is shown. |
| `Shared` | What the app and its extension both need from the system |
| `Rights` | The entitlements, with critical alerts and without |
| `AppTests`, `ScreenTests` | Run in a simulator |

[`Firstline.xcconfig`](Firstline.xcconfig) has what a publisher decides: the app's ID, the relay and whether Apple allows critical alerts. Nothing else names them. [Publishing the iPhone app](../../docs/publish-iphone.md) goes through all of it.

## Building

On a Mac with Xcode 26 or newer:

```sh
brew install xcodegen
xcodegen generate
open Firstline.xcodeproj
```

Without a team it runs in the simulator. Started with `-demo`, it shows made-up servers and pages and uses no network. With `-dark` too, it's dark.

## Testing

`Kit` is tested against the examples in [`apps/contract`](../contract), which also keep its `Words.swift` the same as the Android app's, on a Mac or on any computer with Docker:

```sh
docker run --rm -v "$PWD/../..:/firstline" -w /firstline/apps/ios/Kit swift:6.2 swift test
```

On a Mac, **Product → Test** runs everything. `ScreenTests` keeps a picture of each screen in light, in dark and with the largest text. CI does both, and has the pictures under `screens`.

`sound.sh` makes the sound of a page with ffmpeg. The headings use [Barlow Condensed](https://github.com/jpt/barlow), as in the console. Its license, the SIL Open Font License, is named in the font file itself.

## What nobody has tried yet

The package is compiled and tested on Linux. Everything that needs iOS was written without a Mac: it was only checked against Apple's documentation. That's `App`, `Extension`, `Shared`, both test folders, the keychain in `Kit/Sources/FirstlineKit/Vault.swift`, and the project itself. CI on a Mac is the first to compile them. Take a line out of this list when you've seen it work.

In a simulator:

- The app builds, and `AppTests` and `ScreenTests` pass
- Every screen in light, in dark and with large text, and once with VoiceOver

On a real iPhone, because a simulator can't show it:

- Pairing with the camera, and by opening the link on the phone itself
- The token arrives from Apple, and the relay takes it
- A test within a few seconds, with the phone locked, with its text and not only "Firstline needs you"
- The sound of a page: loud enough, its full length, and through a Focus with time-sensitive notifications on
- **Acknowledge** without unlocking the phone, and the notification that says so
- **Acknowledge** in flight mode: "Not acknowledged" has to come, loudly, after ten minutes at most
- **Acknowledge** in flight mode, then the network comes back within a minute
- A page after a restart, before the phone was unlocked: "Firstline needs you", loudly
- Settings changed one by one under **Will it wake you?**: each has to show up when you return to the app
- The app deleted and installed again: it must not know the old server any more
- A phone that nobody opened the app on for two days: Firstline still counts it as reachable
- With critical alerts: a page in silent mode, with a Focus on and the volume at zero
