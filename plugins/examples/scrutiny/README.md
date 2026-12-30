# Scrutiny

[Scrutiny](https://github.com/AnalogJ/scrutiny) watches the health of your drives. Its own messages come when a drive fails and never when it's fine again. Firstline asks every 30 minutes. A new problem counts after two answers in a row, so within about an hour.

Use Firstline 0.24 or later and Scrutiny 0.9.3 or later. From that version on, Scrutiny lists a drive as fine again when it recovers. Older versions keep reporting the failure until you archive or remove the drive. The [Starosdev fork](https://github.com/Starosdev/scrutiny) clears the failure too.

Enter the address of Scrutiny. Pick `scrutiny-drives` and **Drives in Scrutiny**. Then open the report under **Signals > Monitors**. **Edit** has **Try it**, which sends the request once and shows what it finds. Turn the report on in its menu when that's right. It makes a check for each drive that fails its own check, Scrutiny's or both. The serial number keeps it the same check if the drive letters move.

Read **A drive is failing** and take it over if it fits your pool or array. The responder can then use it when one of those checks fails.
