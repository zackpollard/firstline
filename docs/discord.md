# On call with Discord

A page mentions you, and that’s what rings. Press **Acknowledge** to stop escalation. That tells the team you saw the page, and nothing else changes. For an hour after you last did something about an incident, its new questions and approvals mention you themselves, without a page. If you don’t answer, a page follows. **Take over** gives you the incident. **Hand back** returns it to the responder.

Firstline connects to Discord by itself, so nothing has to reach it from outside.

## Set it up

1. In Firstline, open **On call → Channels → Add a channel → Discord** and keep **A bot**. Follow **Make an app in Discord**, press **New Application** and name it Firstline. Use it for nothing else, because Firstline replaces the commands that the app has.
2. Under **Installation**, set **Install Link** to **None**, and save it. Then turn off **Public Bot** under **Bot**, and save that too. Otherwise anybody who knows the app’s ID can add the bot to a server of theirs, and its channels show up when you choose a chat.
3. Under **Bot**, press **Reset Token**, copy the bot token and enter it.
4. Press **Link my account** and follow the link or scan the QR code. The first time, it adds the bot to a server of yours, which only the app’s owner can do now. After that it opens the bot’s profile. Send the bot the text that Firstline shows, in its private chat and within ten minutes. Wait for **Linked**.
5. Your private chat is ready now. For a channel in the server, press **Find a chat** and choose it. A private channel only shows up once you’ve added the bot to it in the channel’s settings. Everybody else who works on incidents there links their own account to the same bot, by adding a private chat or the same channel.
6. Save and test it. The test makes the same sound as a page.

Turn on **Every incident** to see the ones that don’t need you too, such as those the responder fixes by itself. They come without a sound.

Leave **Approve from this chat** off unless you want to make decisions in Discord. Anyone with access to your unlocked Discord account can use your permissions. A channel doesn’t inherit the owner’s approval rights.

The link that adds the bot asks for what it uses and nothing more: View Channel, Send Messages, Send Messages in Threads, Create Public Threads, Attach Files, Read Message History and Add Reactions. When you link your account, Firstline also turns on the app’s **Message Content Intent**. Without it, Discord leaves out the text of what people write in a thread.

## What rings

- **A page in a channel mentions you.** That takes a linked account. Until then it mentions nobody, and rings only for those who get a notification for every message there.
- **Everything else is a silent message**, in a channel and in your private chat with the bot. Changes to a card make no sound either.
- **Do Not Disturb silences pages too**, and so does muting the server or the channel. Discord can also hold back notifications on your phone while it’s open on a computer. If a page has to wake you, add a second channel, such as a phone call or [an app that sounds in silent mode](phone.md).

## In a channel

An incident has one card and one thread in a channel, however many people get their pages there. Turn off **One thread per incident** to have everything in the channel itself. The bot answers when somebody presses a button, sends a command, mentions it, replies to one of its messages or writes in an incident’s thread. It leaves everything else alone. Somebody who isn’t linked is told so in private, at most once a day.

Until somebody who’s paged there has linked their account, everybody in the channel can press **Acknowledge**, and it counts as the person who was paged. No other button works.

Everybody in the channel can read what’s in the threads: details, questions, output and proposed actions. Use your private chat for what they shouldn’t see.

Discord puts a thread away when nobody has written there for three days, and the next message brings it back. A private chat has no threads, so reply to the card there.

## During an incident

**Open** takes you to the thread if there is one, or to the console. Read the card, open its recent steps, or ask for **Timeline** or **Last output**. Write in the thread, or reply to the card, to talk to the responder. Send text in your own words, because photos, files and forwarded messages aren’t passed on. Choose an answer, or press **Other answer** and type yours in the form.

Read the exact action and its risk before you press **Approve**. Then confirm with **Yes, run it** within one minute, or choose **Back**. Approval covers one run. The message then says how it went and, once that’s known, whether it helped. If the action is too long or has something in it that Firstline masks, there’s no button, and you review it in the console. **Why it asks**, **Ran since then** and **Tried before** mean [the same as in Telegram](telegram.md#during-an-incident).

A [rule that the responder suggests](responder.md#suggested-rules) comes as a silent message in the incident’s thread. An admin answers it there [the same way as in Telegram](telegram.md#suggested-rules).

**Take over**, **Hand back** and **Resolve** ask once more. Taking over or resolving stops [a command](responder.md#approving-a-command) that was approved and hasn’t ended.

After an incident the card changes without a sound, and shows what the responder learned and which questions could wait.

Use `/status` for health and maintenance, `/incidents` for open work, `/oncall` for coverage, `/responder` for current work and `/help` for a reminder. They work in your private chat with the bot and in the channels that Firstline uses. Only you see the answer. Nothing is pinned, because Discord posts a message about each pin, so `/incidents` is the way to what’s open.

## If approving takes your passkey

If you [turned that on](passkeys.md#ask-for-it-before-you-approve), a request for approval has no **Approve** button in your private chat. It says so and has a link to the console instead. **Deny** still works here. In a channel, others who may approve keep the button, and pressing it does nothing for you. The same goes for a suggested rule.

Discord may open that link in a browser of its own, where you aren’t signed in and may have no passkeys. So have it use yours: tap your picture, then the gear, and choose your browser under **Web Browser**. Some versions have it elsewhere. **Send the link to Discord** in your profile shows whether it worked.

## When something’s wrong

The channel’s page in Firstline says what Discord refused and what to do about it.

- **The bot never answers.** Turn on **Message Content Intent** under **Bot** in the app’s settings, and save it there.
- **A button says that the interaction failed.** Firstline wasn’t connected just then, or too slowly. That press doesn’t count, also not later, so press again. What you wrote meanwhile isn’t lost.
- **The bot is missing a permission.** Allow it in the channel’s settings, or press **Find a chat** in **Add a channel** and add the bot to the server again.
- **The bot can’t write to you.** Share a server with it, and allow direct messages from that server in its privacy settings.
- **A card is out of date.** Discord limits how often a message that’s older than an hour can change. New questions and approvals still arrive, and the card follows later.
- **An incident has no thread yet.** Discord limits how many new ones there can be. What’s asked goes under the card until then.

## Only pages, without a bot

Choose **A webhook address** to get pages as text in one channel. In Discord, open **Integrations → Webhooks** in the channel’s settings, make one and copy its URL. A page then has no buttons and mentions nobody, and links to where you can acknowledge it. Channels that you added this way before keep working.

## What this builds on

Discord’s documentation of [the Gateway](https://docs.discord.com/developers/events/gateway) and [its events](https://docs.discord.com/developers/events/gateway-events), [presses and forms](https://docs.discord.com/developers/interactions/receiving-and-responding), [commands](https://docs.discord.com/developers/interactions/application-commands), [components](https://docs.discord.com/developers/components/reference), [messages](https://docs.discord.com/developers/resources/message), [channels](https://docs.discord.com/developers/resources/channel), [threads](https://docs.discord.com/developers/topics/threads), [applications](https://docs.discord.com/developers/resources/application), [invite links](https://docs.discord.com/developers/topics/oauth2#bot-authorization-flow), [permissions](https://docs.discord.com/developers/topics/permissions), [rate limits](https://docs.discord.com/developers/topics/rate-limits) and [close codes](https://docs.discord.com/developers/topics/opcodes-and-status-codes).
