# Immich for Firstline

Lets the responder ask [Immich](https://immich.app) how full its disk is, how far its queues are and which version runs, and let a paused queue go on. It brings three runbooks, and a rule that a failing machine learning container only makes Immich degraded.

To install it, choose [immich-1.0.0.json](../../immich-1.0.0.json) under **Settings > Plugins > Add a plugin**.

It needs an API key of an admin, with the permissions `server.storage` and `queue.read`. Add `queue.update` only if you want the request that lets a queue go on. The queues need Immich 2.4 or newer.

The runbooks and the rule go by the names of your checks, such as "Immich" and "Immich machine learning".
