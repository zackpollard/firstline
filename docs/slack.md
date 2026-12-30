# On call with Slack

A page mentions you, and that’s what rings. Press **Acknowledge** to stop escalation. That tells the team you saw the page, and nothing else changes. For an hour after you last did something about an incident, its new questions and approvals mention you themselves, without a page. If you don’t answer, a page follows. **Take over** gives you the incident. **Hand back** returns it to the responder.

Firstline connects to Slack by itself, so nothing has to reach it from outside.

## Set it up

1. In Firstline, open **On call → Channels → Add a channel → Slack** and keep **A bot**. Follow **Make an app in Slack**, choose your workspace and press **Create**. The link fills in the [manifest](https://docs.slack.dev/reference/app-manifest) with the permissions that the bot uses and nothing more. Each workspace needs an app of its own. Use it for nothing else, because another program with the same tokens would take some of its messages.
2. Under **Basic Information → App-Level Tokens**, generate a token with `connections:write`. Under **OAuth & Permissions**, install the app and copy the bot token. In some workspaces an admin has to allow that. Enter both tokens, from the same app.
3. Press **Link my account** and follow the link or scan the QR code. Send the bot the text that Firstline shows, in its private chat and within ten minutes. Wait for **Linked**.
4. Your private chat is ready now. For a channel, send `/invite @Firstline` there, then press **Find a chat** and choose it. Everybody else who works on incidents there links their own account to the same bot, by adding a private chat or the same channel.
5. Save and test it. The test makes the same sound as a page.

Turn on **Every incident** to see the ones that don’t need you too, such as those the responder fixes by itself. Use it in a channel, because [each message in your private chat makes a sound](#what-rings).

Leave **Approve from this chat** off unless you want to make decisions in Slack. Anyone with access to your unlocked Slack account can use your permissions. A channel doesn’t inherit the owner’s approval rights.

## What rings

- **A page in a channel mentions you.** That takes a linked account. Until then it mentions nobody, and rings only for those who get a notification for every message there.
- **There are no silent messages in Slack.** What else comes in a channel mentions nobody. But in your private chat with the bot, each message makes a sound. Changes to a card never do.
- **You follow a thread once you’ve written in it.** Slack then tells you about each new message there. To stop that, open the thread’s menu and turn off its notifications.
- **[Pausing notifications](https://slack.com/help/articles/214908388-Pause-your-Slack-notifications) silences pages too.** Muting the channel leaves only a badge. Slack can also hold back notifications on your phone while you’re active on a computer. If a page has to wake you, add a second channel, such as a phone call or [an app that sounds in silent mode](phone.md).

## In a channel

An incident has one card and one thread in a channel, however many people get their pages there. Turn off **One thread per incident** to have everything in the channel itself. The bot answers when somebody presses a button, sends a command, mentions it, replies to one of its messages or writes in an incident’s thread. It leaves everything else alone. Somebody who isn’t linked is told so in private, at most once a day.

Until somebody who’s paged there has linked their account, everybody in the channel can press **Acknowledge**, and it counts as the person who was paged. No other button works.

Everybody in the channel can read what’s in the threads: details, questions, output and proposed actions. Use your private chat for what they shouldn’t see.

## During an incident

**Open** takes you to the thread if there is one, or to the console. Read the card, open its recent steps, or ask for **Timeline** or **Last output**. Write in the thread, or reply to the card, to talk to the responder. Send text in your own words, because photos, files and forwarded messages aren’t passed on. Choose an answer, or press **Other answer** and type yours in the form.

Read the exact action and its risk before you press **Approve**. Then confirm with **Yes, run it** within one minute, or choose **Back**. Approval covers one run. The message then says how it went and, once that’s known, whether it helped. If the action is too long or has something in it that Firstline masks, there’s no button, and you review it in the console. **Why it asks**, **Ran since then** and **Tried before** mean [the same as in Telegram](telegram.md#during-an-incident). Slack folds long messages. If that could hide some of the action, the message says so above it. Open all of it before you decide.

A [rule that the responder suggests](responder.md#suggested-rules) comes as a message in the incident’s thread. An admin answers it there [the same way as in Telegram](telegram.md#suggested-rules). In your private chat, where each message makes a sound, it’s on the incident’s card instead, and **Review the rule** opens the console.

**Take over**, **Hand back** and **Resolve** ask once more. Taking over or resolving stops [a command](responder.md#approving-a-command) that was approved and hasn’t ended.

After an incident the card changes without a sound, and shows what the responder learned and which questions could wait.

Use `/firstline status` for health and maintenance, `/firstline incidents` for open work, `/firstline oncall` for coverage, `/firstline responder` for current work and `/firstline help` for a reminder. They work in your private chat with the bot and in the channels that Firstline uses, but not in a thread, because Slack has no commands there. Only you see the answer. Nothing is pinned, because Slack posts a message about each pin, so `/firstline incidents` is the way to what’s open.

## If approving takes your passkey

If you [turned that on](passkeys.md#ask-for-it-before-you-approve), a request for approval has no **Approve** button in your private chat. It says so and has a link to the console instead. **Deny** still works here. In a channel, others who may approve keep the button, and pressing it does nothing for you. The same goes for a suggested rule.

Slack may open that link in a browser of its own, where you aren’t signed in and may have no passkeys. So have it use yours:

- On Android, turn off **Preferences → Advanced → Open web pages in app**.
- On an iPhone, choose your browser under **Preferences → Advanced → Web browser**.

Some versions have these elsewhere, and a workspace can demand a browser of its own. **Send the link to Slack** in your profile shows whether it worked.

## When something’s wrong

The channel’s page in Firstline says what Slack refused and what to do about it.

- **The bot never answers.** Turn on **Socket Mode** in the app’s settings, and check that both tokens are from the same app.
- **A button shows an error.** Firstline wasn’t connected just then, or too slowly. That press doesn’t count, also not later, so press again. What you wrote meanwhile isn’t lost.
- **The bot isn’t in the channel.** Send `/invite @Firstline` there. If you renamed the app, use its new name.
- **The app is missing a permission.** Copy the manifest from **Add a channel** into **App Manifest** in the app’s settings, then install the app again.
- **A card is out of date.** Your workspace doesn’t let older messages be changed. An owner can allow it under [Workspace settings → Permissions → Message editing](https://slack.com/help/articles/115004868646-Manage-permissions-for-message-editing-and-deletion). Until then, approvals go on in new messages.

## Only pages, without a bot

Choose **A webhook address** to get pages as text in one channel. In Slack, make an [incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks) for it and copy its URL. A page then has no buttons and mentions nobody, and links to where you can acknowledge it. Channels that you added this way before keep working.

## What this builds on

Slack’s documentation of [Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode), [messages](https://docs.slack.dev/reference/methods/chat.postMessage) and [changing them](https://docs.slack.dev/reference/methods/chat.update), [text formatting](https://docs.slack.dev/messaging/formatting-message-text), [rich text](https://docs.slack.dev/reference/block-kit/blocks/rich-text-block), [containers](https://docs.slack.dev/reference/block-kit/blocks/container-block), [presses](https://docs.slack.dev/reference/interaction-payloads/block_actions-payload), [forms](https://docs.slack.dev/surfaces/modals), [commands](https://docs.slack.dev/interactivity/implementing-slash-commands), [looking up messages](https://docs.slack.dev/messaging/retrieving-messages) and [rate limits](https://docs.slack.dev/apis/web-api/rate-limits).
