#!/usr/bin/env python3
"""Makes the sound of a loud page: python3 sound.py && ffmpeg -i page.wav -c:a libvorbis -q:a 4 app/src/main/res/raw/page.ogg

Three rising notes, twice, then a short rest. The phone repeats it. The overtones carry through a
blanket or a door, where a clean tone gets lost.
"""

import math
import struct
import wave

RATE = 44100
NOTES = [(880.0, 0.15), (1108.7, 0.15), (1318.5, 0.28)]
OVERTONES = [(1, 1.0), (2, 0.55), (3, 0.4), (4, 0.2), (5, 0.12)]


def note(pitch: float, seconds: float) -> list[float]:
    count = int(RATE * seconds)
    out = []
    for i in range(count):
        t = i / RATE
        # A few milliseconds at each end, so that it doesn't click.
        edge = min(1.0, i / (RATE * 0.004), (count - i) / (RATE * 0.02))
        out.append(edge * sum(level * math.sin(2 * math.pi * pitch * n * t) for n, level in OVERTONES))
    return out


def rest(seconds: float) -> list[float]:
    return [0.0] * int(RATE * seconds)


call = [s for pitch, seconds in NOTES for s in note(pitch, seconds) + rest(0.04)]
sound = call + rest(0.12) + call + rest(0.85)
peak = max(map(abs, sound))
with wave.open("page.wav", "wb") as file:
    file.setnchannels(1)
    file.setsampwidth(2)
    file.setframerate(RATE)
    file.writeframes(b"".join(struct.pack("<h", int(32000 * s / peak)) for s in sound))
