# A phone that wakes you

A page only helps if you hear it. Phones hold back what they don't think matters, most of all at night, and nothing on a phone treats Firstline as important until you say so. Each way of being paged has its own settings for that.

|                      | iPhone in silent mode | Android in silent mode | Acknowledging |
| -------------------- | --------------------- | ---------------------- | ------------- |
| Pushover             | sounds, once set up   | sounds, once set up    | in the app |
| ntfy                 | sounds, once set up   | sounds, once set up    | one press on the notification |
| [Telegram](telegram.md), [Slack](slack.md), [Discord](discord.md) | stays quiet | stays quiet | in the chat |
| Firstline by itself  | stays quiet           | stays quiet            | one press on the notification, on Android only |
| [Firstline's Android app](android.md) | there's none | sounds | one press on the notification |

Use two of them. Firstline sends a page to all your channels at once, and acknowledging one stops the rest. A good pair is Pushover, ntfy or the Android app to wake you, and Firstline itself on your home screen to look and decide.

The console has the same steps under **On call > Channels**. Press **Night** beside a channel, or **Will it wake you?** for the device you're holding.

## Pushover

- **iPhone:** in Pushover's settings, turn on critical alerts for **emergency priority** and choose how loud they are. They sound in silent mode and through a Focus. They're off until you do that.
- **Android:** hold **Do Not Disturb** in the quick settings until its own page opens. Press **Apps**, then **Add apps**, choose Pushover and allow all its notifications. For silent mode, let Pushover play its sounds as alarms, which is in its own settings.

A page repeats every minute for an hour, until somebody acknowledges it in the app or anywhere else.

## ntfy

- **iPhone:** in the ntfy app's settings, turn on **Critical alerts for max priority**. They sound in silent mode and through a Focus. It's off until you do that, and it takes version 1.9 or newer.
- **Android:** in the ntfy app's settings, turn on **Keep alerting for highest priority**. A page then sounds until you look at it, at the volume of your alarms, which silent mode leaves alone.
- **Android with ntfy.sh:** open the topic too and choose **Enable instant delivery** in its menu. Otherwise a page can wait until you pick the phone up. With a server of your own, and in the app from F-Droid, it's always on.

As of December 2026, ntfy loses some messages to iPhones, mostly in the first 23 minutes of an hour. A server of your own doesn't help, because every server reaches iPhones through ntfy.sh. Until [that's fixed](https://github.com/binwiederhier/ntfy/issues/2249), have a second channel on an iPhone. Android with instant delivery isn't affected.

**Acknowledge** is sent by the ntfy app itself, so the phone has to be able to reach Firstline's address. If it can't, the notification stays.

## Firstline itself

Open the console on your phone, install it, and press **Set up this device** under **On call > Channels**.

- **iPhone:** in Safari, press Share, then **Add to Home Screen**, and open Firstline from there. A web page makes no sound in silent mode, so turn that off at night. To get through a Focus, add Firstline to its apps in the phone's settings.
- **Android:** in the browser's menu, press **Add to home screen**. Chrome takes the permission away from sites that send a lot and are hardly ever opened, but never from installed ones. Then:
  - In the phone's settings, open **Apps**, then your browser, then its battery use, and choose **Unrestricted**. Otherwise a page can wait until you pick the phone up.
  - Send a test, hold its notification until the settings come up, and turn on **Override Do Not Disturb**. In silent mode it still makes no sound.

**Acknowledge** in the notification works without opening anything, also on the lock screen. It then says who acknowledged it, or that the page is over. If Firstline can't be reached, it says loudly that nothing was acknowledged, and opens the page.

Firstline notices when a page doesn't arrive on a phone that usually says so, and then pages the next person after a minute instead of waiting. **Last arrived** beside a channel is when that phone last said so.

## The Android app

A pager that's Firstline's own. A page sounds as an alarm: in silent mode too, and through Do Not Disturb once you allow it. It goes on for two minutes, or until you touch the notification. **Acknowledge** works on the lock screen without unlocking the phone, unless it's set to hide there what messages say.

You have to build it yourself for now. [The Android app](android.md) says how to install it and how to pair your phone. The app lists by itself what would keep a page quiet on that phone, and takes you to each setting. Its channel has a **Night** button like the others.

Pages come through Google, which can't read them, or through an app that supports [UnifiedPush](https://unifiedpush.org), such as ntfy.

**On an iPhone** there's no Firstline app. Use Pushover or ntfy with critical alerts to wake you, and Firstline itself on your home screen.

## Try it at night

**Send a test** is as loud as an urgent page. Switch the phone to silent, lock it, and send one.

A phone that has been lying still for an hour or two sleeps deeper than one you've just locked. **Page me in 2 hours** finds out what a page does then: press it before you go to bed, put the phone where it always lies, and don't touch it. The test says when it was sent, so in the morning you can tell whether it came right away. It isn't an incident, and nobody else is paged.

Do it again after you change phones, or after a large update of the phone's system.

## How loud a page is

Everything comes as loud as the channel can, except what can really wait. That's a page that isn't urgent and reaches you within the hours you chose. ntfy gets that one with priority 4 instead of 5, and Pushover with high priority, which sounds once, instead of emergency.

If you haven't set any hours, or they cover the whole week, Firstline can't tell when you sleep, so every page is as loud as an urgent one. Your hours are in your profile.

## Signing in

Your phone stays signed in for 30 days after you last opened Firstline there, and for 90 days at most. So that you don't have to look for a password at night, Firstline tells you a week before it ends, and again two days before: with a quiet message through your channels, during your hours or in the day, and at the top of the console. Sign in again when you see it.

A page still arrives when you're signed out, and **Acknowledge** still works.
