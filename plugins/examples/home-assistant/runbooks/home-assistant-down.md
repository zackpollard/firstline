---
slug: home-assistant-down
title: Home Assistant doesn't answer
checks: ["Home Assistant"]
---
1. Find out whether it's still starting. After an update it can take ten minutes until it answers, because it changes its database first. The log says so. Don't restart it in that time.
2. If it answers, ask for `home-assistant-status`. **Recovery mode** means that it couldn't read its configuration: say which file and line the log names. **Safe mode** means that somebody started it without custom integrations.
3. If the log names a custom integration in `custom_components/` right after an update of Home Assistant, that integration is the likely cause. Tell a person which one, and don't delete it.
4. If the database is damaged or its disk is full, say so. Home Assistant can run without its history, but throwing the history away is for a person to decide.
5. Before you propose a restart, check the configuration with `home-assistant-check-config`.
