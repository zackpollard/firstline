---
slug: unifi-device-offline
title: A UniFi device is offline
checks: ["Devices in UniFi – *"]
---
1. Ask for `unifi-devices` and see how many are gone. It shows 100 devices at most, so on a larger site go by the checks that fail. Several at once usually hang on one switch or one power supply. Start there. `unifi-device-log` says when each went offline and whether it does that often.
2. State 4 is an update and 5 new settings. Both should end by themselves within minutes, so wait. State 11 means that the device has power but has lost its way to the network.
3. Find out what it means for people before you say that something is down. A device can lose UniFi and still pass on traffic. If an access point is really gone, phones and laptops move to the next one, and some rooms may have weak Wi-Fi. If a switch is really gone, so is all that hangs on it.
4. Ask the person on call to look at its light, its cable and the port it gets its power from. Open ${url} to see which port that is. Don't cut the power of a port that other things hang on.
5. If the device is gone for good, remove it in UniFi, and the next report leaves it out. If it's only switched off for a while, mute its check in Firstline, and unmute it when it's back.
