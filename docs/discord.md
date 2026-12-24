# On call with Discord

Only a page makes a sound, so a sound means you’re needed. Press **Acknowledge** to stop escalation. That tells the team you saw the page, and nothing else changes. **Take over** gives you the incident. **Hand back** returns it to the responder.

Firstline connects to Discord by itself, so nothing has to reach it from outside.

## Set it up

1. Open [Discord’s developer portal](https://discord.com/developers/applications), choose **New Application** and name it Firstline. On its **Bot** page, choose **Reset Token** and copy the token. Use an app of its own for Firstline, because it replaces the commands the app has.
2. In Firstline, open **On call → Channels → Add a channel → Discord** and enter the token. Choose **Link my account** and follow the link. The first time, it adds the bot to a server of yours. After that it opens the bot’s profile. Send the bot the code as a direct message within ten minutes, and wait for **Linked**.
3. To get your pages in that private chat, save and test the channel. The test makes the same sound as a page.
4. For a channel in the server, choose **Find a chat** and pick it. A private channel only shows up once you’ve added the bot to it in the channel’s settings. Everybody else who works on incidents there links their own account to the same bot, by adding a private chat or the same channel in Firstline.
5. Turn on **Every incident** to see the ones that don’t need you too. They’re shown without a sound.
6. Leave **Approve from this chat** off unless you want to make decisions on this device. Anyone with access to your unlocked Discord account can use your permissions. A channel doesn’t inherit the owner’s approval rights.

The link asks for what the bot uses and nothing more: View Channel, Send Messages, Send Messages in Threads, Create Public Threads, Attach Files, Read Message History and Add Reactions. When you link your account, Firstline also switches on the app’s **Message Content Intent**. Without it, Discord leaves out the text of what people write in a thread.

## What rings

- A page mentions you, so it also rings where a server only notifies you about mentions. That takes a linked account. Until then a page in a channel mentions nobody, and rings only for those who get a notification for every message there.
- Everything else is a silent message, and changes to the card are edits.
- Muting the server or the channel, or **Do Not Disturb**, also silences pages. Discord can also hold back notifications on your phone while it’s open on a computer. If a page has to wake you, add a second channel, such as a phone call.

## In a channel

An incident has one card in the channel, and a thread that hangs from it, however many people get their pages there. Turn off **One thread per incident** to have everything in the channel itself. Discord puts a thread away when nobody has written there for three days, and the next message brings it back.

Write in the thread, reply to one of the bot’s messages or mention the bot to talk to the responder. The bot leaves everything else alone. What it answers to a button or a command is only shown to whoever used it.

Until somebody who’s paged there has linked their account, everybody in the channel can press **Acknowledge**, and it counts as the person who was paged. No other button works.

A private chat has no threads. Reply to the card there.

## During an incident

**Open** takes you to the thread if there is one, or to the console. Read the card, expand recent steps, or ask for **Timeline** or **Last output**. Send text in your own words, because photos, files and forwarded messages aren’t passed on. Choose an answer, or press **Other answer** and type yours in the form.

Read the exact action and its risk before pressing **Approve**, then confirm with **Yes, run it** within one minute or choose **Back**. Approval covers one run. The message then says how it went and, once that’s known, whether it helped. An action that’s too long for one message has no **Approve** button, so review it in the console. **Why it asks**, **Ran since then** and **Tried before** mean [the same as in Telegram](telegram.md#during-an-incident).

**Take over**, **Hand back** and **Resolve** ask once more. Taking over or resolving stops [a command](responder.md#approving-a-command) that was approved and hasn’t ended.

After an incident the card changes without a sound, and shows what the responder learned and which questions could wait.

Use `/status` for health and maintenance, `/incidents` for open work, `/oncall` for coverage, `/responder` for current work and `/help` for a reminder.

## When something’s wrong

The channel’s page in Firstline says what Discord refuses.

- **The bot needs more permissions.** Follow the link from the form again, or change what the bot may do in the channel’s settings in Discord.
- **It can’t write to you.** Share a server with the bot, and allow direct messages from that server in its privacy settings.
- **It doesn’t see what you write.** Switch on **Message Content Intent** on the **Bot** page of your app and save it there.
- **A button says that the interaction failed.** Firstline wasn’t connected just then. Press it again. What you wrote meanwhile isn’t lost.
- **A card is behind.** Discord limits how often a message that’s older than an hour can change. New questions and approvals still arrive, and the card follows later.

## Only pages, without a bot

Choose **A webhook address** to get pages as text. In the channel’s settings in Discord, open **Integrations → Webhooks**, make one and copy its URL. It has no buttons, mentions nobody and can’t read answers.

## What this builds on

Discord’s documentation of [the Gateway](https://docs.discord.com/developers/events/gateway) and [its events](https://docs.discord.com/developers/events/gateway-events), [presses and forms](https://docs.discord.com/developers/interactions/receiving-and-responding), [commands](https://docs.discord.com/developers/interactions/application-commands), [components](https://docs.discord.com/developers/components/reference), [messages](https://docs.discord.com/developers/resources/message), [channels](https://docs.discord.com/developers/resources/channel), [threads](https://docs.discord.com/developers/topics/threads), [applications](https://docs.discord.com/developers/resources/application), [invite links](https://docs.discord.com/developers/topics/oauth2#bot-authorization-flow), [permissions](https://docs.discord.com/developers/topics/permissions), [rate limits](https://docs.discord.com/developers/topics/rate-limits) and [close codes](https://docs.discord.com/developers/topics/opcodes-and-status-codes).
