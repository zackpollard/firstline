# Firstline app privacy

Firstline is a pager for a server you or your organisation run. This page covers the [Android app](android.md). The iPhone app is being tested and isn't available yet. [Its relay](relay.md) keeps nothing.

## Pairing your phone

The app reads the pairing code on your phone. It uses the camera only when you choose to scan. It doesn't save or send the pictures. You can type the code instead.

Once you confirm the server address, the app asks for a push address where it can receive pages. It sends your server the pairing code, the name you gave the phone, the app version and the fact that it runs on Android. It also sends the push address and the keys your server needs to encrypt pages for this phone.

Your server links the phone to your account. It stores the push address and keys together in encrypted form. It keeps a hash of the one-time code and of the key it gives the app to manage this phone's channel. The app never gets your password or browser session. When you open the console, you sign in through your browser.

## Delivering a page

Your server sends the page directly to a push service. Google Play services can deliver it, or you can [choose a UnifiedPush app](android.md#without-google). The app looks for these services on the phone so it can offer that choice.

The push service acts as a relay. It can see which server sends to which push address, when a message is sent and how quickly it should arrive. Each message is encrypted for your phone and padded to the same size. The relay can't read the page or its links. Your server asks the relay to hold a message for up to an hour if it can't deliver it. The provider decides what connection records it keeps and for how long.

The app tells your server when a page arrives. It checks whether a page still needs an answer and sends your acknowledgement when you press **Acknowledge**. The server records deliveries and acknowledgements. The app also checks its channel, sends changes to its push address or version and asks for tests. It uses HTTPS to talk to your server.

## What stays on the phone

The app keeps server addresses, names, push addresses, keys, settings and recent pages in an encrypted file. Android holds the key on the phone. The file stays out of backups and transfers to another phone. The app keeps the last 100 messages from the past 30 days. A page can stay beyond that count while it sounds or waits for an acknowledgement to go through.

Anyone who can see your lock screen may be able to read or acknowledge a page. Check your notification settings. You decide whether loud pages may sound through Do Not Disturb.

## Removing your data

[Unpair the phone](android.md#take-a-phone-away) to remove its channel and clear that server's pages from the app. If you press **Forget it anyway** while the server is out of reach, the app keeps the pairing details it needs to try removal again. You can delete the channel in the console yourself.

If you lose the phone, delete its channel and sign its browser out. That stops new pages. It can't erase pages already on the phone.

Ask the person who runs your server about access to your data, how long they keep records and how to have them removed. Removing a phone doesn't erase the server's incident history. For more about what access a phone has, see [Security](security.md#the-app-on-a-phone).

## Who publishes the app

Ungodly Hour Software publishes the Firstline app. For questions about this page or the app's privacy, [open an issue](https://github.com/zackpollard/firstline/issues). Everybody can read those, so for anything private use the address on the app's page in the store.
