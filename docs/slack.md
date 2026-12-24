# On call with Slack

A page mentions you, and that’s what rings. Press **Acknowledge** to stop escalation. That tells the team you saw the page, and nothing else changes. **Take over** gives you the incident. **Hand back** returns it to the responder.

Firstline [connects to Slack by itself](https://docs.slack.dev/apis/events-api/using-socket-mode), so Slack doesn’t have to reach it and nothing has to be open to the internet.

## Set it up

1. In Firstline, open **On call → Channels → Add a channel → Slack** and keep **A bot**. Follow **Make an app in Slack**, choose your workspace and create the app. The link fills in [the manifest](https://docs.slack.dev/reference/app-manifest) with the permissions that Firstline uses and no others. Each workspace needs an app of its own. Use this one for nothing else, because another program with the same tokens would take some of its messages.
2. Under **Basic Information → App-Level Tokens**, generate a token with `connections:write`. Under **OAuth & Permissions**, install the app and copy the bot token. In some workspaces an admin has to allow that. Enter both tokens, from the same app.
3. Choose **Link my account** and follow the link or scan the QR code. Send the bot the text that Firstline shows, in its private chat and within ten minutes. Wait for **Linked**.
4. Your private chat is ready now. For a channel, send `/invite @Firstline` there, then press **Find a chat** and choose it. Everybody else who works on incidents there links their own account to the same bot, by adding a private chat or the same channel.
5. Save and test it. The test sounds like a page.

Turn on **Every incident** to see the ones that don’t need you too, such as those the responder fixes by itself. Use it in a channel, because [each message in your private chat makes a sound](#what-rings). Leave **Approve from this chat** off unless you want to make decisions in Slack. Anyone with access to your unlocked Slack can use your permissions. A channel doesn’t inherit the owner’s approval rights.

## What rings

- **A page in a channel mentions you.** That takes a linked account. Until then it mentions nobody, and rings only for those who get a notification for every message there.
- **There are no silent messages in Slack.** What else comes in a channel mentions nobody. But in your private chat with the bot, each message makes a sound.
- **You follow a thread once you’ve written in it.** Slack then tells you about each new message there. To stop that, open the thread’s menu and turn off its notifications.
- **[Pausing notifications](https://slack.com/help/articles/214908388-Pause-your-Slack-notifications) silences pages too.** Muting the channel leaves only a badge. Slack can also hold back notifications on your phone while you’re active on a computer. If a page has to wake you, add a second channel, such as a phone call.

## In a channel

An incident has one card and one thread in a channel, however many people get their pages there. The bot answers when somebody presses a button, sends `/firstline`, mentions it, replies to one of its messages or writes in an incident’s thread. It leaves everything else alone. Somebody who isn’t linked is told so in private, at most once a day.

Until somebody who’s paged there has linked their account, everybody in the channel can press **Acknowledge**, and it counts as the person who was paged. No other button works.

Everybody in the channel can read what’s in the threads: details, questions, output and proposed actions. Use your private chat for what they shouldn’t see.

## During an incident

Read the card, open its steps, or ask for **Timeline** or **Last output**. Write in its thread to talk to the responder. Send text in your own words, because files and messages that you share from elsewhere aren’t passed on. Choose an answer or press **Other answer**, which opens a field to write in.

Read the exact action and its risk before you press **Approve**. Then confirm with **Yes, run it** within one minute, or choose **Back**. Approval covers one run. Slack folds long messages, and this one says so if that could hide some of the action. Open all of it before you decide. If the action is too long or has something in it that Firstline masks, there’s no button, and you review it in the console. [What the message says about an action](telegram.md#during-an-incident) is the same as in Telegram.

`/firstline` takes `status`, `incidents`, `oncall`, `responder` and `help`. It works in your private chat with the bot and in the channels that Firstline uses, but not in a thread, because Slack has no commands there. Only you see the answer, and it’s gone when you reload Slack. Nothing is pinned, because Slack posts a message about each pin, so `/firstline incidents` is the way to what’s open.

## When something’s wrong

The channel’s page in Firstline says what Slack refused and what to do about it.

- **The bot never answers.** Turn on **Socket Mode** in the app’s settings, and check that both tokens are from the same app.
- **A button shows an error.** Firstline wasn’t connected just then. Press it again. What you wrote meanwhile isn’t lost.
- **The bot isn’t in the channel.** Send `/invite @Firstline` there. If you renamed the app, use its new name.
- **The app is missing a permission.** Copy the manifest from **Add a channel** into **App Manifest** in the app’s settings, then install the app again.
- **Cards stay out of date.** Your workspace doesn’t let older messages be changed. An owner can allow it under [Workspace settings → Permissions → Message editing](https://slack.com/help/articles/115004868646-Manage-permissions-for-message-editing-and-deletion). Until then, approvals go on in new messages.

## A webhook address

Choose **A webhook address** if you only want pages in a channel. An [incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks) has no buttons that act and no threads, and nobody has to link an account. A page links to where you can acknowledge it. Channels that you added this way before keep working.

## Slack’s documentation

The adapter follows Slack’s pages about [Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode), [messages](https://docs.slack.dev/reference/methods/chat.postMessage) and [changing them](https://docs.slack.dev/reference/methods/chat.update), [text formatting](https://docs.slack.dev/messaging/formatting-message-text), [rich text](https://docs.slack.dev/reference/block-kit/blocks/rich-text-block), [containers](https://docs.slack.dev/reference/block-kit/blocks/container-block), [presses](https://docs.slack.dev/reference/interaction-payloads/block_actions-payload), [forms](https://docs.slack.dev/surfaces/modals), [commands](https://docs.slack.dev/interactivity/implementing-slash-commands), [looking up messages](https://docs.slack.dev/messaging/retrieving-messages) and [rate limits](https://docs.slack.dev/apis/web-api/rate-limits).
