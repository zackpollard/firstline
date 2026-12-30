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

Keep the release ID in [gradle.properties](gradle.properties) for good. Debug builds add `.debug`, so you can install both. Each needs its own pairing.

## Building

With Java 21 and the Android SDK, in this folder:

```sh
./gradlew installDebug       # puts it on the phone or emulator that's connected
./gradlew testDebugUnitTest  # also tests it against the examples in apps/contract
./gradlew lintDebug          # has to find nothing
./gradlew assembleRelease    # unsigned unless ANDROID_KEYS is set
```

## Releases

Local builds default to `dev` and build number 1. [android-version.sh](../../.github/scripts/android-version.sh) prints both Gradle properties for the current commit. A tag like `v0.25.0` gives `0.25.0`. Without a tag you get `dev-` and the short commit ID. The number counts seconds from 1 January 2026 UTC to the commit. Use a newer commit for each Play upload. A second build of the same commit has the same number.

```sh
../../.github/scripts/android-version.sh
./gradlew assembleRelease -PversionName=0.25.0 -PversionCode=31406917
```

For a signed build, set `ANDROID_KEYS` in the environment or use `-PANDROID_KEYS=/path/to/folder`. Keep the folder outside the checkout. It holds the keystore and a private `key.properties` file. Set `storeFile` to the file name in that folder, and fill in `keyAlias`, `storePassword` and `keyPassword`. Keep passwords out of commands and logs.

- [Android release](../../.github/workflows/android-release.yml) tests a published tag and attaches the verified APK and checksum. To run it again, give the full tag, including the `v`.
- [Google Play internal test](../../.github/workflows/play.yml) runs by hand for the owner. Choose the same tag to get the same version. It runs `bundleRelease` with the separate upload key. For the first upload, tick the box to build only. Download the `play-bundle` artifact and upload the AAB in Play Console.

[google_app.py](../../.github/scripts/google_app.py) uses Python 3 and OpenSSL. Set `GOOGLE_PLAY_KEY` to the whole service account JSON in the environment. Run these from the repository root.

```sh
python3 -B -m unittest discover -s .github/scripts
python3 .github/scripts/google_app.py look
python3 .github/scripts/google_app.py send app-release.aab internal
python3 .github/scripts/google_app.py listing /path/to/screenshots
```

[store.sh](store.sh) uses ImageMagick 7 to draw the icon and feature graphic in [store/en-GB](store/en-GB). The listing command replaces the English (UK) text, icon, feature graphic and phone screenshots. Give it a folder with two to eight PNG screenshots in filename order.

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
