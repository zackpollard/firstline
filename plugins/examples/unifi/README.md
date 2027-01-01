# UniFi

Tells Firstline when one of the internet lines of a UniFi gateway goes down, even while another one keeps everybody online, and when a switch or an access point drops off the network. The responder can also look up past outages and what the gateway wrote in its log. It only reads.

Use Firstline 0.27 or later, and a gateway or console with UniFi OS. It asks every five minutes. A problem counts after two answers in a row, so within about ten minutes, and it's over with the first good answer without it.

1. In UniFi Network, go to **Settings > Control Plane > Integrations** and make an API key. UniFi gives it the rights of whoever makes it, so it can usually change your network. Firstline only sends it with the requests in this plugin and with what you approve.
2. Choose [unifi-1.0.0.json](../../unifi-1.0.0.json) under **Settings > Plugins > Add a plugin**, and enter the address, the key and the site.
3. Open each report under **Signals > Monitors**. **Edit** has **Try it**, which sends the request once and shows what it finds. Turn it on in its menu when that's right.
4. Read the two runbooks and take them over if they fit.

**The certificate.** Enter an address with `https://`, because without it the key goes through your network for anybody to read. Firstline then only sends it to a server whose certificate it can check. The one that UniFi makes for itself is for the name `unifi.local`, and nobody else has signed it. Either put a reverse proxy with a proper certificate in front of UniFi, or make Firstline [trust that one](../../../docs/configuration.md#certificates-from-your-own-authority), have the name `unifi.local` lead to your gateway, and enter `https://unifi.local`.

**Watch your lines from outside too.** If the gateway itself is down, or all of its lines, a Firstline somewhere else can't ask it. The report then fails and says so, but it can't say which line it is. A ping to each line's address from outside does, if the line has a fixed one and answers pings.
