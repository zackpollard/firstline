# Passkeys

A passkey lives in your phone, your computer, a password manager or a USB key. It signs only after your face, your fingerprint or a PIN. In Firstline it does two things: it signs you in, and it can sign what you approve, so that a browser or chat you left open isn't enough to approve as you. Nobody has to have one.

Passkeys need an https address with a name. [Configuration](configuration.md#passkeys) says how to get one.

## Add one

Open your profile and press **Add a passkey**. The browser asks where to keep it. One that your phone or password manager syncs also works on your other devices and comes back with a new phone. If yours isn't synced, add a second one on another device.

After that, press **Use a passkey** when you sign in. There's no email address to type.

## Ask for it before you approve

Without this, whoever has your unlocked phone or an open browser of yours can approve as you. With it, they also need your face, finger or PIN.

1. Get a link to your profile onto the phone that your pages reach. In your profile, press **Turn on** beside **Ask for my passkey before I approve**. There's a QR code, and a button that sends the link to your chat. Use the button if you have a chat: at night you'd come the same way.
2. On the phone, open the link and press **Try my passkey**. If that works, an approval will too.
3. Back in the dialog, press **Turn on** and confirm with your passkey.

From then on, **Approve** in the console brings up your phone's or computer's own prompt. If you leave it, nothing runs. Firstline also asks when you run a tool yourself that the rules would ask about, and when you change who or what may act, such as people, tokens, rules, plugins and hosts. That includes adding a rule that the responder suggested. Then it first shows what you agree to. Denying never takes a passkey.

In your chats, **Approve** goes away and a link to the console takes its place, also on a suggested rule. You can still deny and decline there. The switch **Approve from this chat** keeps its setting for when you turn this off again.

When a passkey is added to your account or removed from it, or this is turned off, Firstline tells you through your channels, without waking you. If it wasn't you, somebody else is in your account. A group and a channel that only gets urgent pages don't hear of it.

[Security](security.md#your-passkey-before-you-approve) says what it covers, what it doesn't protect against, and how to check in the audit log what was signed.

## When something's wrong

- **A chat app opens the link in a browser of its own.** You aren't signed in there, and it may have no passkeys. Open the page in your own browser, and change the app's setting: in [Telegram](telegram.md#if-approving-takes-your-passkey), [Slack](slack.md#if-approving-takes-your-passkey) or [Discord](discord.md#if-approving-takes-your-passkey).
- **The browser finds no passkey.** It may be on another device. Most browsers can use your phone's: choose that in the prompt and scan the code. Both need Bluetooth on.
- **"Your browser doesn't trust this page's certificate."** Browsers refuse passkeys once somebody has clicked away such a warning. Install your authority's certificate on that device.
- **"Something between this browser and Firstline removes the Firstline-Passkey header."** Let that header through your reverse proxy. Most pass on headers they don't know.
- **"This changed while you were looking."** Something about the action is different now, or somebody corrected how it went the last time. Read it again, then approve it.
- **"Firstline is being updated."** Two versions run for a moment, and the older one wouldn't ask. Turn it on once the update is through.
- **Your passkey is lost.** Use another one and remove the lost one in your profile, which signs out your other browsers. If it was the only one, an admin removes it under **Settings > People**. If you're the only admin, run `firstline remove-passkeys` [on the server](configuration.md#passkeys). Both of these turn the asking off, so turn it on again when you have a new one.
- **Firstline has a new address.** Passkeys belong to the old one, so nobody can use theirs, and nobody is asked for one until they've added a new one. Your profile and the log say so, and whoever had turned the asking on gets a message.
