---
slug: home-assistant-devices-unavailable
title: Devices are unavailable in Home Assistant
checks: ["Home Assistant devices*", "Zigbee*", "Z-Wave*"]
---
Home Assistant itself runs in this state. The question is how much is gone at once.

1. Look at a few entities with `home-assistant-entity`, and compare since when they're unavailable.
   - **One device**: most likely its battery, its power or its distance. That's for a person at home.
   - **Everything of one integration at the same minute**: what connects them is gone. For Zigbee and Z-Wave that's the stick and the program that talks to it. For devices in the network it's the access point, the switch or the maker's cloud.
   - **Everything at once**: Home Assistant was restarted, or lost its own network.
2. Look at that program or device first. When a USB stick has got another name after a restart of the host, the log says that it can't open the port.
3. When the cause is gone and the devices don't come back, propose `home-assistant-reload-integration` with one of them. It's much smaller than a restart.
4. Never open, close, unlock or switch anything to test it. Somebody may be standing there.
