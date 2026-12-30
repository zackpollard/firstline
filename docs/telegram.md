# On call with Telegram

A sound means you’re needed. Press **Acknowledge** on a page to stop escalation. That tells the team you saw the page, and nothing else changes. For an hour after you last did something about an incident, its new questions and approvals come without a page. They make the sound themselves, and you answer them right there. If you don’t, a page follows. **Take over** gives you the incident. **Hand back** returns it to the responder.

## Set up your phone

1. Open the verified BotFather chat in Telegram. Send `/newbot`, choose a name and username, and keep the token private. Use a dedicated bot so another reader cannot take its updates.
2. In Firstline, open **On call → Channels → Add a channel → Telegram**. Enter the token, choose **Link my account**, then follow the link or scan the QR code. Press **Start** in the private chat within ten minutes. Wait for **Linked**, then save and test the channel. The test makes the same sound as a page.
3. For a group, add the bot and allow it to send and pin messages and manage topics. Use a forum for topics. Link privately first, then replace the number with the group’s ID. To find that, open the group at web.telegram.org/a. The address ends with the ID, such as `#-1001234567890`. Keep the minus sign. Everybody else who works on incidents in the group links their own account to the same bot, by adding a private chat or the same group as a channel. Without topics, reply directly to the incident card.
4. Turn on **Every incident** to see the ones that don’t need you too, such as those the responder fixes by itself. Each gets its card without a sound when it opens, and the card then follows it to the end. A page about one still makes its sound. You also get what’s open when you turn it on, and nothing that was over by then. In a group, it’s enough that one of you turns it on.
5. Leave **Approve from this chat** off unless you want to make decisions in Telegram. Anyone with access to your unlocked Telegram account can use your permissions. A group doesn’t inherit the owner’s approval rights.

## A group nobody is linked to

A group can be a channel before anybody has linked their account: from Firstline 0.8 or older, from the config files, or when an admin added it for somebody. Until its owner does, everybody in the group can press **Acknowledge** on a page, and it counts as the person who was paged. No other button works, and the responder doesn’t get what people write there.

If it’s your channel, open **On call → Channels** and press **Link my account** beside it. Then press **Start** in the private chat. Now only you and others who linked their own account can acknowledge there.

## In a group

An incident has one topic and one card in a group, however many people get their pages there. The bot answers when somebody presses a button, sends a command, replies to one of its messages or writes in an incident’s topic. It leaves everything else alone. Somebody who isn’t linked is told so in private, at most once a day. Telegram limits how many topics a bot can make in a short time. Until it takes the next one, questions and approvals come in the group itself and name their incident.

## During an incident

**Open** takes you to the topic when available or the console. Read the card, which is pinned once somebody is needed, expand recent steps, or ask for **Timeline** or **Last output**. Reply in the topic or to the card to talk to the responder. Send text in your own words, because photos, files and forwarded messages aren’t passed on. Choose an answer or press **Other answer** and reply to the prompt. Answers that are too long for a button are listed with numbers. If somebody deletes an incident’s topic, Firstline makes a new one with a new card.

Read the exact action and its risk before pressing **Approve**. **Why it asks** is Firstline’s own: the rule that asks, and how often the action ran lately. **Ran since then** appears when the same action ran after this was asked. **Tried before** says when exactly this was done for the same kind of incident, and whether it helped. If any of that changes before you press, nothing runs and the message shows how it is now. The quoted reason is the caller’s explanation, which nobody checked. Without topics, the message also names its incident. Confirm with **Yes, run it** within one minute or choose **Back**. Approval covers one run. The message then says how it went and, once that’s known, whether it helped. **May have run** means that nobody knows how it ended, so check before you repeat it. **Deny** lets you add a reason. Review masked or oversized actions in the console. That includes a script with something in it that looks like a password, even if it’s only a variable, as in `Bearer $TOKEN`. Repository diffs require an opted-in administrator’s private chat.

**Take over**, **Hand back** and **Resolve** ask once more. That message loses its button when you press it, or after a minute. Taking over or resolving stops [a command](responder.md#approving-a-command) that was approved and hasn’t ended, and the message says so if there is one. While you have the incident, the responder can’t run its own scripts or connect networks.

## If approving takes your passkey

If you [turned that on](passkeys.md#ask-for-it-before-you-approve), a request for approval has no **Approve** button in your private chat. It says so and has a link to the console instead. **Deny** still works here. In a group, others who may approve keep the button, and pressing it does nothing for you. The same goes for a suggested rule.

Telegram may open that link in a browser of its own, where you aren’t signed in and passkeys don’t work. So have it use yours:

- On Android, turn off **Settings → Chat Settings → Enable In-App Browser**.
- On an iPhone, choose your browser under **Settings → Data and Storage → Open Links in**.

Some versions have these elsewhere. **Send the link to Telegram** in your profile shows whether it worked.

## Suggested rules

When the responder [suggests a rule](responder.md#suggested-rules), a message about it comes to the incident’s topic, or to the chat if there are no topics. It makes no sound, and it also comes when the incident is over. It says what the rule would allow, for which tool, its exact pattern, what the incident had to ask for, how often people were asked for such things in the last 30 days, and where the rule goes in the list. What the responder says about it is quoted.

An admin who turned on **Approve from this chat** can answer there, for 14 days. Press **Approve** and confirm with **Yes, add the rule** within one minute, or choose **Back**. If your rules changed since you saw the message, it shows how it is now, and you decide again. **Decline** takes one press. To say why, or to change the rule first, open it in the console. If you aren’t an admin, the buttons only tell you that.

There’s no **Approve** on a rule that’s too long for a message, has something masked in it, or has to go into [your config files](config-files.md#policy-rules). Afterwards the message says who added or declined it.

## After an incident

The card changes without a sound. **When you have time** lists the questions that could wait. Press an answer, or reply to the card if there’s only one. With several, press the button with the question’s number first. An answer from the console or another chat shows up here too.

**What it learned** unfolds to what Firstline wrote down for next time. **See what it learned** opens it in the console, where you can correct it.

Use `/status` for health and maintenance, `/incidents` for open work, `/oncall` for coverage, `/responder` for current work and `/help` for a reminder. If rich messages are refused, the bot switches to simpler text. Check the channel page for delivery and permission errors.
