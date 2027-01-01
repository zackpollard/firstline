# Publishing the iPhone app

The iPhone app is being tested. It isn't available yet. Its code is in [`apps/ios`](../apps/ios/README.md), and it has never run on a real iPhone.

These steps are for the person who publishes the app. If you run your own Firstline server, you can skip them.

Do them in this order. You can start testing while you wait for Apple to allow critical alerts. Without them, an iPhone in silent mode stays silent.

You need a Mac with Xcode 26 or newer for step 6, and an iPhone with iOS 17 or newer. For uploads from April 2027, use Xcode 27 or newer.

## 1. Join Apple's developer program

[Enroll](https://developer.apple.com/programs/enroll/) with an Apple Account that has two-factor authentication. It's 99 USD a year.

As a person, you sign with your legal name, and the App Store shows it as the seller. An organization needs a D-U-N-S number and a website of its own, and its name is shown instead.

Then note your **team ID** from the [membership page](https://developer.apple.com/account#MembershipDetailsCard). It has ten characters.

## 2. Choose the names

| What | Example | Where it goes |
| --- | --- | --- |
| The app's ID | `com.ungodlyhoursoftware.firstline` | `APP_ID`, and `FIRSTLINE_RELAY_APP` at the relay |
| The extension's ID | `com.ungodlyhoursoftware.firstline.page` | Follows from it. Always `.page` behind the app's ID. |
| The group that both share | `group.com.ungodlyhoursoftware.firstline` | Follows from it. Always `group.` in front. |
| The relay's address | `push.example.com` | `RELAY`, and `FIRSTLINE_RELAY_URL` with `https://` |

If you publish your own build, choose your own ID and set `APP_ID` in `Local.xcconfig`. The app's ID can't change once a build is at Apple, and the relay's address is in every phone's push address. Choose both to last.

## 3. Register them

In [Identifiers](https://developer.apple.com/account/resources/identifiers/list), press **+** three times:

1. **App Groups:** the group.
2. **App IDs → App:** the app's ID, as an explicit one. Tick **App Groups**, **Push Notifications** and **Time Sensitive Notifications**.
3. **App IDs → App:** the extension's ID, with the same three.

Then open each of the two App IDs, press **Configure** next to App Groups, and choose the group.

## 4. Ask for critical alerts

Ask for **both** IDs on the same day. The extension puts the text on every page, and without the permission for itself iOS turns the page into an ordinary notification, whatever the app may do. Others who asked for the app alone waited a second time.

Only the account holder can ask. Open the app's ID, then **Capability Requests**, find **Critical Alerts** and press **Request**. Do the same for the extension's ID. If it isn't in that list, there's [a form](https://developer.apple.com/contact/request/notifications-critical-alerts-entitlement/). Only members can see what it asks, so the text below may need cutting to fit.

**For the app:**

> Firstline is an on-call pager. It watches the servers and services of the people who run it. When something breaks and needs a person, it pages whoever is on call. That's often at night, when the phone is in silent mode with a Focus on, and nobody else notices the failure until somebody wakes up.
>
> Only two kinds of notification would be critical alerts: a page that somebody has to act on now, and the test that people send to their own phone to check that they'd wake up. Everything else comes as an ordinary notification, such as a page that can wait or the news that an incident is over. The app sends nothing else, and no advertising.
>
> People connect the app to their own Firstline server by scanning a code that the server shows them. Only then does the app ask for the permission, and it says what it's for. They decide on the server which hours and which kinds of page reach this phone, and can switch the phone off there. The app also works without critical alerts, and tells people what they'd miss.
>
> The contents of a page are encrypted end to end. A notification service extension decrypts them on the phone. It has to keep the alert critical while it puts in the text, so I'm asking for both bundle IDs: `com.ungodlyhoursoftware.firstline` and `com.ungodlyhoursoftware.firstline.page`.

**For the extension:**

> This is the notification service extension of `com.ungodlyhoursoftware.firstline`, an on-call pager. I asked for critical alerts for the app on the same day.
>
> The contents of a page are encrypted end to end, so the push from Apple only carries a fixed text. This extension decrypts the page on the phone and puts its title and text into the notification. It never makes a notification critical by itself: it keeps what the push already says, and makes pages that can wait quieter. Without the entitlement for the extension too, iOS delivers an urgent page as an ordinary notification, and the person on call sleeps on.

An answer takes between a day and some weeks, and **Capability Requests** shows where it is. Go on without waiting. If Apple says no, answer with an example: what broke, at what time, and what it cost that nobody woke up.

## 5. Make the push key and start the relay

1. In [Keys](https://developer.apple.com/account/resources/authkeys/list), press **+**, give it a name and tick **Apple Push Notification service**. Press **Configure** and choose sandbox and production, and a team-scoped key.
2. Download the `.p8` file. Apple gives it out **once**. Keep a copy with your other secrets, never in the repository.
3. Note the **key ID**, ten characters.
4. Start the relay as in [Running a relay](relay.md), with the app's ID, the team ID, the key ID and the file.
5. Open `https://push.example.com/healthz`. Look for `"ok": true` with no `problem`. If Apple is unreachable, the relay reports the problem for three minutes before `ok` turns false.

## 6. Build it and try it on your phone

Put your values into `apps/ios/Local.xcconfig`, which git leaves alone:

```
RELAY = push.example.com
DEVELOPMENT_TEAM = ABCDE12345
```

Then, in `apps/ios`:

```sh
brew install xcodegen
xcodegen generate
open Firstline.xcodeproj
```

In Xcode, sign in under **Settings → Accounts**, connect the iPhone, choose it at the top and press **Run**.

Then pair it with your Firstline:

1. In the console, open **On call > Channels** and press **Pair a phone**. It only speaks of the Android app there, but the code is the same.
2. In the app, press **Scan the code** and allow the camera. If the camera doesn't work, press **Type the code in** in the app and **Can't scan it?** in the console.
3. The app asks whether you want to get pages from your Firstline's address. Check the address, give the phone a name, press **Get pages** and allow notifications.
4. A test comes right away. Then go through **Will it wake you?** in the app, which lists the settings that would keep a page quiet.

After that, go through [what nobody has tried yet](../apps/ios/README.md#what-nobody-has-tried-yet).

## 7. Try it yourself with TestFlight

1. In [App Store Connect](https://appstoreconnect.apple.com/apps), press **+ → New App** and choose the app's ID. The name has to be free in the App Store.
2. In Xcode, choose **Any iOS Device** and **Product → Archive**, then **Distribute App → TestFlight & App Store**.
3. Under **TestFlight**, add yourself to an internal test group and give that group the build. Install it on your iPhone with TestFlight.
4. Send a test again with the phone locked. This build uses Apple's production push service. The build from Xcode used the sandbox.

Set the version and build number in `Local.xcconfig` before you archive. Raise the build number for every upload. You can also pass both to `xcodebuild`, along with the relay address without `https://`.

```sh
xcodebuild archive -project Firstline.xcodeproj -scheme Firstline \
  -destination generic/platform=iOS -archivePath Firstline.xcarchive \
  MARKETING_VERSION=0.26.0 CURRENT_PROJECT_VERSION=1 RELAY=push.example.com
```

### Let GitHub do it

[The workflow](../.github/workflows/testflight.yml) builds, signs and sends the app from GitHub's Macs. In your copy of the repository, make an environment called `release` that only `main` and version tags may use. Add a tag ruleset for `v*` as well, so that nobody but you can make such a tag: whoever can, gets at the keys. Then put these into the environment:

| Secret | What it is |
| --- | --- |
| `APPLE_CERTIFICATE`, `APPLE_CERTIFICATE_PASSWORD` | An **Apple Distribution** certificate with its key, as a `.p12` file in base64, and what opens it |
| `APPLE_PROFILE`, `APPLE_PROFILE_PAGE` | An **App Store Connect** profile for each of the two IDs, in base64. Make them after step 3, because a profile only knows what the ID had then. |
| `APPLE_UPLOAD_KEY`, `APPLE_UPLOAD_KEY_ID`, `APPLE_ISSUER_ID` | A key from **App Store Connect → Users and Access → Integrations**, with the role Developer |
| `APPLE_RELAY` | The relay's address, without `https://`. It isn't secret, but this keeps it out of the log. |

Two variables are optional. `APPLE_APP_ID` is the app's ID if you chose your own. Set `APPLE_CRITICAL_ALERTS` to `YES` once Apple allows critical alerts and you've made new profiles.

Then run **iPhone app to TestFlight** under **Actions**. It uses the last release's version and a build number that always rises.

The app uses the encryption built into iOS. Check the [export compliance questions](https://developer.apple.com/help/app-store-connect/reference/app-information/export-compliance-documentation-for-encryption/) against your build before you upload it. The app sets `ITSAppUsesNonExemptEncryption` to false.

## 8. Once Apple allows critical alerts

1. For both IDs, open **Capabilities**, turn on **Critical Alerts** and save.
2. Add `CRITICAL_ALERTS = YES` to `Local.xcconfig`, raise `CURRENT_PROJECT_VERSION`, and build. A build with it can't be signed before.
3. After the update, the app shows "A silent iPhone stays silent" until people press **Allow**. The relay and the servers stay as they are.

Then send a test with the phone in silent mode and a Focus on.

## 9. Before it goes into the App Store

- Check the terms for distributing the app under Firstline's AGPL license through the App Store.
- Publish a **privacy policy**. [The contract](apps.md#the-relay) explains what the relay sees and what it passes on to Apple.
- Answer Apple's [privacy questions](https://developer.apple.com/app-store/app-privacy-details/). Check what the proxy in front of your relay logs, including addresses.
- Give Apple a test server with made-up services for the review. Include the address, a test account and the steps to get a pairing code in the notes.

## Each year

Renew the membership, and send yourself a test. Give people another channel beside the app, because the relay, the key and the membership all hang on you.
