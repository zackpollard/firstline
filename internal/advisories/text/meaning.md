### What it means

It only matters to people who installed a plugin that brings code in {{.Languages}}. Whoever wrote that plugin, or sends it something to read, may be able to do more than the language allows. The advisory says how much.

- On Linux, on amd64 and arm64, the kernel still locks the plugin's process. It has no files, no network and none of Firstline's secrets, and can only ask Firstline for what the plugin may do anyway. It could still stop the server by using up what its container has.
- Elsewhere code only runs if an admin allowed it without that lock. There it could do everything that Firstline can.
