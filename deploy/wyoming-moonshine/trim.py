"""Cut the quiet lead-in and tail off an utterance before it goes to Moonshine.

The device streams audio from the wake word, so a clip often starts with a second or more of
low-level hiss before the speech. On 2026-11-29 Moonshine returned an empty transcript for such
clips, and read the same clips correctly once the lead-in was cut off. Only numpy is needed, so
the test runs without the model.
"""

import numpy as np

SAMPLE_RATE = 16000
FRAME = SAMPLE_RATE // 50  # 20 ms
PAD = int(0.3 * SAMPLE_RATE)  # kept on each side of the speech
FLOOR_PERCENTILE = 10
FLOOR_MULTIPLE = 4.0
MIN_THRESHOLD = 0.002  # never treat hiss below this level as speech
PEAK_FRACTION = 0.15  # speech is at least this share of the clip's loud level; a hiss ramp is not
MAX_GAP_FRAMES = 10  # loud frames closer than 200 ms belong to one stretch of speech
MIN_RUN_FRAMES = 15  # a stretch shorter than 300 ms is a click or chime tail, not speech


def trim_silence(audio: np.ndarray) -> np.ndarray:
    """Return audio without the quiet part before the first and after the last loud frame.

    Stretches of loud frames shorter than MIN_RUN_FRAMES are ignored, because the device's own
    chime often leaves a blip at the very start of the clip. Audio with no real stretch of speech
    is returned unchanged, so a clip the model could have read is never turned into nothing.
    """
    frames = len(audio) // FRAME
    if frames == 0:
        return audio

    levels = np.sqrt(np.mean(audio[: frames * FRAME].reshape(frames, FRAME) ** 2, axis=1))
    threshold = max(
        FLOOR_MULTIPLE * np.percentile(levels, FLOOR_PERCENTILE),
        PEAK_FRACTION * np.percentile(levels, 95),
        MIN_THRESHOLD,
    )

    loud = np.flatnonzero(levels > threshold)
    if loud.size == 0:
        return audio

    # Split the loud frames into stretches wherever the gap is longer than MAX_GAP_FRAMES.
    breaks = np.flatnonzero(np.diff(loud) > MAX_GAP_FRAMES) + 1
    stretches = [s for s in np.split(loud, breaks) if s[-1] - s[0] + 1 >= MIN_RUN_FRAMES]
    if not stretches:
        return audio

    start = max(stretches[0][0] * FRAME - PAD, 0)
    end = min((stretches[-1][-1] + 1) * FRAME + PAD, len(audio))

    return audio[start:end]
