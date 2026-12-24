---
slug: immich-disk-full
title: The disk with the photos is full
checks: ["Immich storage*", "Immich disk*"]
---
1. Ask how full it is with the request `immich-storage`. It's about the disk that holds the uploads. The database can be on another one, so look at that as well.
2. Find out what grew: database backups in `backups/`, videos in `encoded-video/`, thumbnails in `thumbs/`, or the photos themselves in `upload/` and `library/`.
3. **Never delete anything in `upload/` or `library/`.** Those are the originals, and Immich can't make them again.
4. Thumbnails and encoded videos can be made again, but that takes hours of work for the machine. Leave that decision to a person.
5. Uploads work again on their own once there's room. The phone apps try again by themselves.
