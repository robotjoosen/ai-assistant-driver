#!/usr/bin/env python3
"""Split a room recording into sound segments and transcribe each one with Moonshine.

Runs on the host that has the Moonshine virtual environment (rocket), because the model lives
there. run.py copies the recording over, runs this, and reads the JSON back.

    ~/wyoming/wyoming-moonshine/.venv/bin/python3 analyze_audio.py recording.wav > segments.json
"""

import json
import sys
import wave

import numpy as np
from moonshine_onnx import MoonshineOnnxModel, load_tokenizer

SAMPLE_RATE = 16000
FRAME = SAMPLE_RATE // 50  # 20 ms
MERGE_GAP_FRAMES = 50  # sound closer than 1 s belongs to one segment
MIN_FRAMES = 10  # 200 ms: shorter is a click, not worth transcribing
PAD_SECONDS = 0.3
MIN_THRESHOLD = 0.004
BLOCK_FRAMES = 250  # 5 s


def load(path: str) -> np.ndarray:
    with wave.open(path, "rb") as wav:
        if wav.getframerate() != SAMPLE_RATE or wav.getnchannels() != 1 or wav.getsampwidth() != 2:
            sys.exit("expected a 16 kHz, 16-bit, mono WAV")
        return np.frombuffer(wav.readframes(wav.getnframes()), dtype=np.int16).astype(np.float32) / 32768.0


def local_thresholds(levels: np.ndarray) -> np.ndarray:
    """Per-frame loudness threshold that follows the room's background level.

    The background can change during a run (a fan starts, someone talks nearby). Each 5 s block
    gets its own floor, the 10th percentile of its frame levels, smoothed over the neighbouring
    blocks; a frame counts as sound when it is more than four times that floor.
    """
    floors = np.array([np.percentile(levels[i : i + BLOCK_FRAMES], 10) for i in range(0, len(levels), BLOCK_FRAMES)])
    smooth = np.array([np.median(floors[max(b - 2, 0) : b + 3]) for b in range(len(floors))])
    per_frame = np.repeat(smooth, BLOCK_FRAMES)[: len(levels)]
    return np.maximum(4 * per_frame, MIN_THRESHOLD)


def find_segments(pcm: np.ndarray) -> tuple[list[tuple[int, int]], float]:
    frames = len(pcm) // FRAME
    levels = np.sqrt(np.mean(pcm[: frames * FRAME].reshape(frames, FRAME) ** 2, axis=1))
    thresholds = local_thresholds(levels)
    loud = np.flatnonzero(levels > thresholds)
    if loud.size == 0:
        return [], float(thresholds.max())

    runs = np.split(loud, np.flatnonzero(np.diff(loud) > MERGE_GAP_FRAMES) + 1)
    return [(int(r[0]), int(r[-1]) + 1) for r in runs if r[-1] - r[0] + 1 >= MIN_FRAMES], float(thresholds.max())


def main() -> None:
    pcm = load(sys.argv[1])
    spans, threshold = find_segments(pcm)

    tokenizer = load_tokenizer()
    model = MoonshineOnnxModel(model_name="moonshine/base")
    pad = int(PAD_SECONDS * SAMPLE_RATE)

    segments = []
    for first, last in spans:
        start, end = first * FRAME, last * FRAME
        clip = pcm[max(start - pad, 0) : min(end + pad, len(pcm))]
        text = tokenizer.decode_batch(model.generate(clip[np.newaxis, :]))[0].strip()
        segments.append(
            {
                "start_s": round(start / SAMPLE_RATE, 3),
                "end_s": round(end / SAMPLE_RATE, 3),
                "rms": round(float(np.sqrt(np.mean(pcm[start:end] ** 2))), 4),
                "peak": round(float(np.abs(pcm[start:end]).max()), 3),
                "text": text,
            }
        )

    json.dump(
        {"duration_s": round(len(pcm) / SAMPLE_RATE, 3), "max_threshold": round(threshold, 4), "segments": segments},
        sys.stdout,
        indent=1,
    )


if __name__ == "__main__":
    main()
