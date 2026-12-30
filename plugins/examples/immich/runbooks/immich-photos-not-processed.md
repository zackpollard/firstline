---
slug: immich-photos-not-processed
title: New photos have no thumbnails, or search doesn't find them
checks: ["Immich machine learning*", "Immich queues*"]
---
Uploads are safe in this state. Only the work afterwards stands still, so there's time to look.

1. Ask for the queues with the request `immich-queues`.
   - A queue that's **paused** with jobs waiting: somebody paused it, or an update did. Ask in the incident before letting it go on, because it may have been paused to spare the machine.
   - A queue that's **active with thousands waiting**: it's working through a backlog, for example after a large import. Compare two answers a few minutes apart. If the number falls, there's nothing to fix.
   - **Many failed jobs** in `smartSearch`, `faceDetection` or `ocr`: the machine learning container is the place to look.
   - **Many failed jobs** in `thumbnailGeneration` or `videoConversion`: look at the server's log for the file they fail on.
2. The machine learning container downloads its models the first time it needs them. Without a way out to the internet it fails each time, and says so in its log.
3. If it was killed for using too much memory, say how much it's allowed and how much it wanted. Restarting alone only helps until the next large batch.
