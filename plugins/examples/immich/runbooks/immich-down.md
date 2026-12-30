---
slug: immich-down
title: Immich doesn't answer
checks: ["Immich", "Immich server*"]
---
1. Look at the state and the last lines of the log of the server's container, and of its database's. The server waits for the database, so a database that restarts over and over is the cause and not a second problem.
2. If the log says that a file called `.immich` is missing, the folder with the photos isn't mounted. **Don't create that file, and don't restart into an empty folder.** Immich would write new photos to the wrong disk. Mount the folder again first.
3. If the log speaks of a migration, an update is changing the database. That can take many minutes on a large library. Restarting in the middle of it makes it worse, so wait and say how far it is.
4. If the disk is full, say so and stop there. A restart doesn't help. See the runbook for a full disk.
5. Only restart the server's container when the database is healthy and the folder is mounted.
