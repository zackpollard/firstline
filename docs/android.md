# The Android app

A pager for your phone. It shows Firstline's pages loudly, in silent mode too, acknowledges them from the lock screen and lists the last ones. For everything else it opens the console in the phone's browser, so sign in there once.

It needs Android 12 or newer, and a Firstline that the phone reaches over HTTPS. Keep a second channel beside it, because a phone can be empty, offline or in another room.

The iPhone app is being tested. It isn't available yet. [A phone that wakes you](phone.md) has what works there.

## Install it

1. On your phone, open [Firstline releases on GitHub](https://github.com/zackpollard/firstline/releases). Under **Assets**, download the file called `firstline-android-<version>.apk`. Pick a release without **Pre-release** unless you want to try a test version.
2. Open the download. If Android asks, go to **Settings** and turn on **Allow from this source** for the browser or file manager you used.
3. Go back and press **Install**, then **Open**. You can turn **Allow from this source** off again.

To update, install the next APK over this one. You stay paired. For help keeping up with releases, add `https://github.com/zackpollard/firstline` to [Obtainium](https://obtainium.imranr.dev/). Firstline doesn't install its own updates.

**If you built the app yourself**, Android treats the release as another app. Pair it again and test it before you [unpair the old copy](#take-a-phone-away). Scan the code in the new copy so the old one doesn't open the link.

Google Play is being tested, not open yet.

### Check the download

You can check the file on a computer before you install it. Download the APK and its `.apk.sha256` file into the same folder. Open a terminal there. Use the version you downloaded in place of `0.25.0`.

```sh
sha256sum -c firstline-android-0.25.0.apk.sha256
apksigner verify --print-certs firstline-android-0.25.0.apk
```

The first check should say **OK**. That means the file matches the download on GitHub. On a Mac, use `shasum -a 256 -c` in place of `sha256sum -c`.

The second check tells you who signed it. [apksigner](https://developer.android.com/tools/apksigner) comes with Android SDK Build Tools. Check that it succeeds and that the **certificate SHA-256 digest** matches this, ignoring capital letters.

```
63F4288A6D9AF8E09F2623BC6A5EB4C2238B0C50A2F930482B81972C6A9D73B4
```

If either check fails, don't install the file.

[Privacy](privacy.md) explains what stays on your phone and what goes to your server.

## Pair it

1. In the console, open **On call > Channels** and press **Pair a phone**. The code works once, for ten minutes. Whoever scans it gets your pages, so don't share it.
2. In the app, press **Scan the code** and allow the camera.
3. The app asks whether you want to get pages from your Firstline's address. Check the address, give the phone a name, press **Get pages** and allow notifications.
4. A test comes right away. Say whether it was loud.
5. Under the test, the app lists the settings that would keep a page quiet. Press the button beside each, and allow what it says.

- **The console is open on the phone itself:** press **open it from here** beside the code.
- **The camera doesn't work:** press **Type the code in** in the app and **Can't scan it?** in the console, and copy both texts. You can paste the whole link instead.

Then [try it at night](phone.md#try-it-at-night).

### What the phone has to reach

Pages come through Google, so they arrive even where the phone can't reach your Firstline. To pair, to acknowledge and to say that a page arrived, it has to reach Firstline's address. If that only works through a VPN, leave the VPN on.

- If a proxy in front of Firstline asks people to sign in, it has to let `/device/` and `/ack/` [through without that](configuration.md#reverse-proxies).
- If your certificates come from an authority of your own, install that authority on the phone. The app trusts what the phone trusts.

## What a page does

- **A page that's loud** sounds as an alarm, at the volume of your alarms, for two minutes or until you touch it. Silent mode doesn't matter. It goes through Do Not Disturb once you've allowed that. When somebody else acknowledges it, the sound stops within 15 seconds.
- **A page that can wait** comes as an ordinary notification. [How loud a page is](phone.md#how-loud-a-page-is) says which those are.
- **Acknowledge** works on the lock screen without unlocking the phone, unless the phone hides there what notifications say. If Firstline can't be reached, the app goes on trying for ten minutes. If that doesn't help, it says loudly that nothing was acknowledged.
- **A newer page about the same incident** takes the place of the older one, even if the older one arrives last.
- **After a restart** no page arrives until you've unlocked the phone once.

The app keeps the last 100 messages for up to 30 days. If a page came late, it says how late.

## Without Google

Google carries the pages, but can't read them. If they shouldn't go through Google at all, or the phone has no Google services, install an app that supports [UnifiedPush](https://unifiedpush.org), such as ntfy, and open it once. Then press your Firstline under **This phone** and choose that app under **How pages get here**. The other app has to stay awake at night, and Firstline tells you if it can't.

If that app gets its messages from a server of your own, that server needs HTTPS. If its address is on a private network, list its host in [`FIRSTLINE_OUTBOUND_ALLOW`](configuration.md). A phone can't point Firstline into your network without that, even an admin's.

## More than one

**Pair with another Firstline** adds one. Each has its own channel, and each page says where it's from.

Pairing again with the same Firstline takes the place of the earlier pairing, also when the code is another person's. The app says so before it does that. So one phone never gets the pages of two people from one Firstline.

## When something's wrong

| The app says | What to do |
| --- | --- |
| This code has expired or was used already | Show a new one in the console. |
| Firstline doesn't answer | Open Firstline's address in the phone's browser. If that doesn't work either, it's [the network, a VPN or a proxy](#what-the-phone-has-to-reach). |
| Nothing arrived | Check that the phone is online, then send another test. If that doesn't arrive either, look at the channel's problem in the console. |
| Pages may not arrive | The phone has no address for its pages, or is getting a new one. The app tries again by itself, and whenever you open it. |
| This phone is switched off in … | Switch the channel on under **On call > Channels**. |
| This phone isn't paired any more | Somebody deleted its channel. Pair it again. |
| This phone can't save anything | Its storage is probably full. Make some room. Pages still come, but the app forgets them with the next restart. |
| Something came that this phone couldn't read | Open the console and see whether it needs you. If it happens again, pair the phone again. |

## Take a phone away

In the app, press your Firstline under **This phone**, then **Unpair**. If Firstline doesn't answer, you can press **Forget it anyway**, and then delete the phone's channel in the console yourself.

**A lost phone:** delete its channel under **On call > Channels**, so it gets nothing more. Then open **Profile and paging** from the menu under your name, and sign the phone's browser out under **Where you're signed in**. Until you do, whoever can unlock the phone can use the console as you. They could also read the pages it already got, and acknowledge those that still wait.

## Build it yourself

You need a computer with Git, Java 21 and the Android SDK, which comes with [Android Studio](https://developer.android.com/studio).

1. On the phone, turn on **USB debugging** in its [developer options](https://developer.android.com/studio/debug/dev-options).
2. Connect the phone to the computer with a cable. Unlock it and allow the computer.
3. On the computer:

   ```sh
   git clone https://github.com/zackpollard/firstline
   cd firstline/apps/android
   ./gradlew installDebug
   ```

   If it can't find the SDK, set `ANDROID_HOME` to the SDK's folder.
4. Turn **USB debugging** off again.

To update it, run `git pull` and `./gradlew installDebug` on the same computer. It signs the app with a key of its own. If you lose that key, unpair and remove your build before you install a new one.

[The developer guide](../apps/android/README.md) has more about building it.
