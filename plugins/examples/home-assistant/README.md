# Home Assistant for Firstline

Lets the responder ask [Home Assistant](https://www.home-assistant.io) whether it's running, look at the state of one entity and check the configuration. It can also propose to reload an integration or restart. It brings two runbooks, a rule that waits five minutes before a restart counts as a failure, and the address of Home Assistant's own tool server.

To install it, choose [home-assistant-1.0.0.json](../../home-assistant-1.0.0.json) under **Settings > Plugins > Add a plugin**.

It needs a long-lived access token. Such a token can do everything that its user can, so make a user for Firstline. Checking the configuration and restarting need an administrator.

It never asks for people, phones, cameras or alarms, and leaves out where the house is.
