# On call with Telegram

Only a page makes a sound. Press **Acknowledge** to stop escalation. That tells the team you saw the page, and nothing else changes. **Take over** gives you the incident. **Hand back** returns it to the responder.

## Set up your phone

1. Open the verified BotFather chat in Telegram. Send `/newbot`, choose a name and username, and keep the token private. Use a dedicated bot so another reader cannot take its updates.
2. In Firstline, open **On call → Channels → Add a channel → Telegram**. Enter the token, choose **Link my account**, then follow the link or scan the QR code. Press **Start** in the private chat within ten minutes. Wait for **Linked**, then save and test the channel. The test makes the same sound as a page.
3. For a group, add the bot and allow it to send and pin messages and manage topics. Use a forum for topics. Link privately first, then enter the group’s numeric chat ID. Each responder links their own account to the same bot. Without topics, reply directly to the incident card.
4. Leave **Approve from this chat** off unless you want to make decisions on this device. Anyone with access to your unlocked Telegram account can use your permissions. A group does not inherit the owner’s approval rights.

## During an incident

**Open** takes you to the topic when available or the console. Read the pinned card, expand recent steps, or ask for **Timeline** or **Last output**. Reply in the topic or to the card to talk to the responder. Send text. Choose an answer or press **Other answer** and reply to the prompt. Answers that are too long for a button are listed with numbers. If somebody deletes an incident’s topic, Firstline makes a new one with a new card.

Read the exact action and its risk before pressing **Approve**. **Why it asks** is Firstline’s own: the rule that asks, and how often the action ran lately. **Tried before** says when exactly this was done for the same kind of incident, and whether it helped. If any of that changes before you press, nothing runs and the message shows how it is now. The quoted reason is the caller’s explanation, which nobody checked. Without topics, the message also names its incident. Confirm with **Yes, run it** within one minute or choose **Back**. Approval covers one run. The message then says how it went and, once that’s known, whether it helped. **Deny** lets you add a reason. Review masked or oversized actions in the console. Repository diffs require an opted-in administrator’s private chat.

**Take over**, **Hand back** and **Resolve** ask once more. That message loses its button when you press it, or after a minute.

## After an incident

The card changes without a sound. **When you have time** lists the questions that could wait. Press an answer, or reply to the card if there’s only one. With several, press the button with the question’s number first. An answer from the console or another chat shows up here too.

**What it learned** unfolds to what Firstline wrote down for next time. **See what it learned** opens it in the console, where you can correct it.

Use `/status` for health and maintenance, `/incidents` for open work, `/oncall` for coverage, `/responder` for current work and `/help` for a reminder. If rich messages are refused, the bot switches to simpler text. Check the channel page for delivery and permission errors.
