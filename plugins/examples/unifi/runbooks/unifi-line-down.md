---
slug: unifi-line-down
title: An internet line is down
checks: ["Internet lines in UniFi – *"]
---
1. Ask for `unifi-lines`. If another line works, most things should go on over that one. What's reached from outside by the dead line's address doesn't, and what a rule in UniFi sends over that line may not. Say which line is down, since when, and what that means here.
2. If every line is down, look at the gateway first and not at the providers. Was it restarted or updated just now? A line can take some minutes to come back.
3. Ask for `unifi-outages` to see how often this line drops and how long it usually takes. Short ones that end by themselves are for the provider. If it has been down for much longer than usual, the modem may have stopped giving the gateway an address. Taking the power from it for a minute often helps then. Ask the person on call before anybody does that.
4. Otherwise ask them to look at the lights of the modem, the cable to the gateway and the provider's page about faults.
5. While the provider repairs it, just this line's check can be muted in Firstline. It stays muted for the next outage too, so unmute it when the line is back.
