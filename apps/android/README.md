# The Android app

A pager for Firstline: it shows pages loudly, acknowledges them, and lists the last ones. Everything else is in the console, which it opens in the phone's browser. [The Android app](../../docs/android.md) is the guide for people who install it. What it says to a server is in [docs/apps.md](../../docs/apps.md).

It runs on Android 12 and newer. Pages come through Google's push service without a Firebase project or an account, or through any app that supports [UnifiedPush](https://unifiedpush.org) on phones without Google. Nothing in it is closed, so F-Droid can build it.

| Folder in `app/src/main/kotlin/firstline/app` | What's in it |
| --- | --- |
| `contract` | Reading codes, messages and answers, and unsealing, as `docs/apps.md` says |
| `keep` | Everything the app remembers: one file, sealed with a key that never leaves the phone |
| `pager` | What happens with a page and with a pairing. It knows nothing of Android, so its tests run without a phone. |
| `phone` | What needs Android: notifications, push messages, background work and the phone's settings |
| `ui` | The screens |

The texts that people meet most are in `Words.kt`, and [`apps/contract/words.json`](../contract/words.json) has them for a test.

The app's ID stands in [`gradle.properties`](gradle.properties) and nowhere else. **Choose it before the first release.** A phone takes an app with another ID for another app, so everybody would have to pair again.

## Building

With Java 21 and the Android SDK, in this folder:

```sh
./gradlew installDebug       # puts it on the phone or emulator that's connected
./gradlew testDebugUnitTest  # also tests it against the examples in apps/contract
./gradlew lintDebug          # has to find nothing
./gradlew assembleRelease    # small, and unsigned
```

CI does the same.

## Trying it

A debug build also takes a server on your own computer, without HTTPS. Start one with `FIRSTLINE_PUBLIC_URL=http://localhost:8080`, let the phone reach it, and open the link of a code:

```sh
adb reverse tcp:8080 tcp:8080
adb shell "am start -a android.intent.action.VIEW -d 'firstline://pair?…'"
```

An emulator needs an image with Google's services for the push messages. These make it as deaf as a phone at night:

```sh
adb shell cmd audio set-ringer-mode SILENT
adb shell cmd notification set_dnd priority
adb shell input keyevent 223                    # screen off
adb shell dumpsys battery unplug
adb shell dumpsys deviceidle force-idle deep    # "unforce" ends it
```

## Sound and lettering

`sound.py` makes the sound of a page. The app has one of its own because a phone's alarm sound can be set to none.

The lettering is the console's: [Atkinson Hyperlegible Next](https://github.com/googlefonts/atkinson-hyperlegible-next) and [Barlow Condensed](https://github.com/jpt/barlow). Their license, the SIL Open Font License, is named in the font files themselves.
