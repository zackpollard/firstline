# Incidents

An incident is where you follow a problem from the first failing check to recovery. Open **Incidents** and choose one to see what's affected, what the responder has tried and what needs an answer. The timeline keeps the decisions and the reasons for them.

Firstline groups related checks using the dependencies you set on components. Sometimes you only learn about a dependency during the outage. For example, uploads stop working and a separate incident opens when a scheduled export fails. Both need the same disk.

## How an incident ends

Once none of its checks fail, an incident moves to **Monitoring**. It resolves by itself after a few quiet minutes. It stays open while a person leads it, a question or an approval waits, somebody has put it on hold, or an impact set by hand is still there. One that somebody opened by hand waits for you to resolve it.

You can also resolve it yourself. If a check still fails, Firstline refuses, unless you say that the check is wrong. The check then counts as unknown until its next alert. If that says that something is broken, the incident opens again or a new one does.

Some tools never say that an alarm is over, for example because its container is gone. Then the [responder can clear the check](responder.md#when-a-source-never-says-that-its-over), once it has looked at the tool. The timeline shows what it saw. From there the incident goes on as after a recovery. It can do that once for each check in an incident. If the alarm comes back after that, only you can say that it's wrong.

## Merge two incidents

Once you know they have the same cause, open the incident you want to close. Choose **Merge into…** from its menu, pick the incident to keep and say why. The [responder](responder.md#when-two-incidents-have-the-same-cause) can also merge incidents.

Both incidents must be open. Keep practice runs separate from real incidents. If a command or another action on the incident you're closing is running or approved to run, wait for it to finish. During an update, wait until all copies of Firstline run the same version.

- Follow the remaining incident for all the checks and affected components. It keeps at least the higher severity, even if someone locked it lower. A lock stays in place. If a person leads either incident, they keep the lead. If both have a lead, the one on the remaining incident stays.
- The other incident keeps its history. Its responder stops, and Firstline withdraws its questions and pending approvals. Permissions you gave for that incident stay there.
- Firstline cancels the closing incident's unanswered page. The remaining incident asks again for outstanding requests for help, using the escalation policy for its new set of components. If it already sent a page that is still waiting for an answer, a new page carries both requests. Acknowledge the new page. Links and buttons from the closed incident tell you where to go.
- An acknowledgement counts for a severity only if the page gave that severity or a higher one. Acknowledging a request for help alone leaves severity alerts on.
- If either was public, the remaining incident is public. Its status page covers the affected public components. If the last update said services had recovered and a hand-set impact still affects a public component, Firstline posts a correction. Old public links lead there. Subscribers to either component get the closing update once.

## Separate them again

If you find a different cause, open the incident marked **Merged into** and choose **Separate again**. Give the reason. Only a person can do this. The incident you merged it into must still be open. If it was merged too, separate that one first.

The incident reopens with the checks that came from it and are still attached. Its history includes the time those checks were failing while the incidents were together. Old pages stay closed.

If the merge paused automatic resolution because the incident was opened by hand or had a hold, separating it lifts that pause unless another hold still applies. The other incident keeps its severity, owner, visibility and title. Check those settings after separating.
