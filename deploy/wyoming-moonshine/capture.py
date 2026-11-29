"""Keep the audio of requests that returned an empty transcript, so a person can listen to it.

Kept apart from server.py so it has no model or Wyoming imports and can be tested with the
standard library only.
"""

import os
import time
import wave
from pathlib import Path

SAMPLE_RATE = 16000
SAMPLE_WIDTH = 2
CHANNELS = 1

# A shorter request is the daemon closing a session, not a lost utterance.
MIN_SECONDS = 0.3
KEEP_FILES = 10


def save_empty_audio(directory: Path, pcm: bytes, keep: int = KEEP_FILES) -> Path | None:
    """Write pcm (16 kHz, 16-bit, mono) as a WAV file and keep only the `keep` newest files.

    Returns the path, or None when the audio is too short to be an utterance.
    """
    seconds = len(pcm) / (SAMPLE_RATE * SAMPLE_WIDTH * CHANNELS)
    if seconds < MIN_SECONDS:
        return None

    directory.mkdir(mode=0o700, parents=True, exist_ok=True)

    path = directory / f"empty-{time.strftime('%H%M%S')}-{seconds:.2f}s.wav"
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "wb") as handle, wave.open(handle, "wb") as wav:
        wav.setnchannels(CHANNELS)
        wav.setsampwidth(SAMPLE_WIDTH)
        wav.setframerate(SAMPLE_RATE)
        wav.writeframes(pcm)

    saved = sorted(directory.glob("empty-*.wav"), key=lambda p: (p.stat().st_mtime_ns, p.name))
    for old in saved[:-keep]:
        old.unlink()

    return path
