---
slug: scrutiny-drive
title: A drive is failing
checks: ["Drives in Scrutiny – *"]
---
1. Look at the pool or array first. Is another drive missing? Is a rebuild under way? Tell the person on call how many more drives it can lose and when the last good backup ran.
2. Ask for `scrutiny-drives` and find the drive by its serial number. The letters in a name like sdb can move after a restart. Check the host and the label against the bay before anybody touches it.
3. Open ${url} and compare the last few readings. Pending sectors and uncorrectable sectors that keep growing need attention now. An old count of reallocated sectors that hasn't moved can wait. Power-on hours alone don't say the drive is failing.
4. Only a person replaces a drive. Leave it in the pool and tell them what you found.
5. To say "I know", mute just this drive's check in Firstline. If the drive has gone, archive it in Scrutiny. The next report leaves it out.
