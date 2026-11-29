#!/usr/bin/env python3
"""Wyoming speech-to-text server around Moonshine (ONNX).

Whisper always encodes a 30 s window, so it needs about 1.2 s on a Raspberry Pi 5 even for one
second of speech. Moonshine's cost grows with the length of the audio: a short voice command
takes 0.3 s with the base model. The daemon talks to this server exactly as it talks to
wyoming-faster-whisper: transcribe, audio-start, audio-chunk..., audio-stop, then a transcript.

Install in a virtual environment:  pip install useful-moonshine-onnx wyoming
Run:  python server.py --uri tcp://127.0.0.1:10301 --model moonshine/base
"""

import argparse
import asyncio
import logging
import time
from functools import partial
from pathlib import Path

import numpy as np
from moonshine_onnx import MoonshineOnnxModel, load_tokenizer
from wyoming.asr import Transcribe, Transcript
from wyoming.audio import AudioChunk, AudioChunkConverter, AudioStop
from wyoming.event import Event
from wyoming.info import AsrModel, AsrProgram, Attribution, Describe, Info
from wyoming.server import AsyncEventHandler, AsyncServer

from capture import save_empty_audio
from fallback import transcribe_via_wyoming
from trim import speech_span, trim_silence

LOGGER = logging.getLogger("wyoming_moonshine")

SAMPLE_RATE = 16000
SAMPLE_WIDTH = 2
CHANNELS = 1
MIN_FALLBACK_SAMPLES = SAMPLE_RATE // 2  # 0.5 s of speech, padding included


class Engine:
    """One Moonshine model, used by one request at a time."""

    def __init__(self, model_name: str) -> None:
        self.model = MoonshineOnnxModel(model_name=model_name)
        self.tokenizer = load_tokenizer()
        self.lock = asyncio.Lock()
        # The first call is slower than the rest, so pay for it at startup.
        self.transcribe(np.zeros(SAMPLE_RATE, dtype=np.int16).tobytes())

    def transcribe(self, pcm: bytes) -> str:
        audio = trim_silence(np.frombuffer(pcm, dtype=np.int16).astype(np.float32) / 32768.0)
        if audio.size == 0:
            return ""

        tokens = self.model.generate(audio[np.newaxis, :])

        return self.tokenizer.decode_batch(tokens)[0].strip()


class Handler(AsyncEventHandler):
    def __init__(
        self, info: Info, engine: Engine, save_empty: Path | None, fallback_uri: str | None, *args, **kwargs
    ) -> None:
        super().__init__(*args, **kwargs)

        self.info_event = info.event()
        self.engine = engine
        self.save_empty = save_empty
        self.fallback_uri = fallback_uri
        self.converter = AudioChunkConverter(rate=SAMPLE_RATE, width=SAMPLE_WIDTH, channels=CHANNELS)
        self.audio = bytearray()

    async def handle_event(self, event: Event) -> bool:
        if Describe.is_type(event.type):
            await self.write_event(self.info_event)
            return True

        if Transcribe.is_type(event.type):
            return True  # English only, so the requested language changes nothing.

        if AudioChunk.is_type(event.type):
            self.audio.extend(self.converter.convert(AudioChunk.from_event(event)).audio)
            return True

        if AudioStop.is_type(event.type):
            pcm = bytes(self.audio)
            self.audio.clear()

            started = time.monotonic()
            async with self.engine.lock:
                text = await asyncio.to_thread(self.engine.transcribe, pcm)

            samples = np.frombuffer(pcm, dtype=np.int16).astype(np.float32) / 32768.0
            level = float(np.sqrt(np.mean(samples**2))) if samples.size else 0.0

            # Sizes, levels and timing only, never the transcript.
            LOGGER.info(
                "transcribed %.2f s of audio (rms %.3f, peak %.2f) in %.2f s, %d characters",
                len(pcm) / (SAMPLE_RATE * SAMPLE_WIDTH * CHANNELS),
                level,
                float(np.abs(samples).max()) if samples.size else 0.0,
                time.monotonic() - started,
                len(text),
            )

            if not text:
                if self.save_empty is not None:
                    saved = save_empty_audio(self.save_empty, pcm)
                    if saved is not None:
                        LOGGER.info("saved empty-result audio to %s", saved.name)

                text = await self.ask_fallback(samples)

            try:
                await self.write_event(Transcript(text=text).event())
            except ConnectionError:
                # The daemon closes the connection without waiting when it ends a session early.
                LOGGER.debug("the client left before the transcript was sent")

            return False  # One utterance per connection, like wyoming-faster-whisper.

        return True


    async def ask_fallback(self, samples: np.ndarray) -> str:
        """Try the second service, but only for a clip that holds a real stretch of speech.

        Whisper tends to invent words for noise, so a clip without speech is not sent.
        """
        span = speech_span(samples)
        if self.fallback_uri is None or span is None or span[1] - span[0] < MIN_FALLBACK_SAMPLES:
            return ""

        clip = (samples[span[0] : span[1]] * 32768.0).astype(np.int16).tobytes()
        started = time.monotonic()
        text = await transcribe_via_wyoming(self.fallback_uri, clip)
        LOGGER.info(
            "moonshine returned nothing; the fallback read %.2f s of audio in %.2f s, %d characters",
            len(clip) / (SAMPLE_RATE * SAMPLE_WIDTH * CHANNELS),
            time.monotonic() - started,
            len(text),
        )
        return text


async def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--uri", required=True, help="for example tcp://127.0.0.1:10301")
    parser.add_argument("--model", default="moonshine/base", help="moonshine/tiny or moonshine/base")
    parser.add_argument(
        "--save-empty",
        type=Path,
        metavar="DIR",
        help="keep the audio of the 10 newest requests that returned no text, for listening",
    )
    parser.add_argument(
        "--fallback-uri",
        metavar="URI",
        help="a second Wyoming speech-to-text service, for example tcp://127.0.0.1:10300, asked when "
        "moonshine returns nothing for a clip that holds speech",
    )
    parser.add_argument("--debug", action="store_true")
    args = parser.parse_args()

    logging.basicConfig(level=logging.DEBUG if args.debug else logging.INFO)

    attribution = Attribution(name="Useful Sensors", url="https://github.com/moonshine-ai/moonshine")
    info = Info(
        asr=[
            AsrProgram(
                name="moonshine",
                description="Moonshine speech-to-text",
                attribution=attribution,
                installed=True,
                version=None,
                models=[
                    AsrModel(
                        name=args.model,
                        description=args.model,
                        attribution=attribution,
                        installed=True,
                        languages=["en"],
                        version=None,
                    )
                ],
            )
        ]
    )

    engine = Engine(args.model)
    LOGGER.info("ready")

    await AsyncServer.from_uri(args.uri).run(partial(Handler, info, engine, args.save_empty, args.fallback_uri))


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
