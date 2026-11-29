"""Ask a second Wyoming speech-to-text service when Moonshine returns nothing.

On 2026-11-29 Moonshine (base and tiny) returned an empty transcript for two real spoken questions
that Whisper tiny.en read correctly. Whisper costs about a second more, so it only runs for the
clips Moonshine gave up on.
"""

import asyncio
import logging
from urllib.parse import urlparse

from wyoming.asr import Transcribe, Transcript
from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.client import AsyncTcpClient

LOGGER = logging.getLogger("wyoming_moonshine")

SAMPLE_RATE = 16000
SAMPLE_WIDTH = 2
CHANNELS = 1
CHUNK_BYTES = 2048
TIMEOUT_SECONDS = 15.0


async def _ask(uri: str, pcm: bytes) -> str:
    target = urlparse(uri)
    async with AsyncTcpClient(target.hostname, target.port) as client:
        await client.write_event(Transcribe(language="en").event())
        await client.write_event(AudioStart(rate=SAMPLE_RATE, width=SAMPLE_WIDTH, channels=CHANNELS).event())
        for offset in range(0, len(pcm), CHUNK_BYTES):
            chunk = AudioChunk(
                rate=SAMPLE_RATE, width=SAMPLE_WIDTH, channels=CHANNELS, audio=pcm[offset : offset + CHUNK_BYTES]
            )
            await client.write_event(chunk.event())
        await client.write_event(AudioStop().event())

        while True:
            event = await client.read_event()
            if event is None:
                return ""
            if Transcript.is_type(event.type):
                return Transcript.from_event(event).text.strip()


async def transcribe_via_wyoming(uri: str, pcm: bytes) -> str:
    """Return the other service's transcript of 16 kHz, 16-bit, mono pcm, or "" if it cannot answer."""
    try:
        return await asyncio.wait_for(_ask(uri, pcm), TIMEOUT_SECONDS)
    except (OSError, asyncio.TimeoutError) as error:
        LOGGER.warning("the fallback speech-to-text service at %s did not answer: %s", uri, type(error).__name__)
        return ""
