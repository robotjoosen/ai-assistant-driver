"""Cut the quiet lead-in and tail off an utterance before it goes to Moonshine.

The device streams audio from the wake word, so a clip often starts with a second or more of
low-level hiss before the speech. On 2026-11-29 Moonshine returned an empty transcript for such
clips, and read the same clips correctly once the lead-in was cut off. Only numpy is needed, so
the test runs without the model.
"""

import numpy as np

SAMPLE_RATE = 16000
FRAME = SAMPLE_RATE // 50  # 20 ms
PAD = int(0.45 * SAMPLE_RATE)  # kept on each side of the speech
FLOOR_PERCENTILE = 10
FLOOR_MULTIPLE = 4.0
MIN_THRESHOLD = 0.002  # never treat hiss below this level as speech
PEAK_FRACTION = 0.15  # speech is at least this share of the clip's loud level; a hiss ramp is not
MAX_GAP_FRAMES = 5  # loud frames closer than 100 ms belong to one burst of sound
MIN_RUN_FRAMES = 15  # the main burst must last 300 ms, or it is a click, not speech
JOIN_GAP_FRAMES = 30  # bursts up to 600 ms apart (the detector's own pause) are one utterance
JOIN_MIN_FRAMES = 12  # a neighbour must last 240 ms to join; shorter ones are blips


def speech_span(audio: np.ndarray) -> tuple[int, int] | None:
    """Return the sample range that holds the speech, with PAD on each side, or None.

    The speech is anchored on the longest burst of sound (the most energy breaks a tie). Bursts close enough to it
    (a pause shorter than the detector's own end-of-speech pause) and long enough to be words join
    it. The short blips the device leaves before the speech, such as its chime, do not, even when
    they are loud: on 2026-11-29 Moonshine returned nothing for clips that began with such blips and
    read them once the blips were cut away. None means no real burst of speech.
    """
    frames = len(audio) // FRAME
    if frames == 0:
        return None

    levels = np.sqrt(np.mean(audio[: frames * FRAME].reshape(frames, FRAME) ** 2, axis=1))
    threshold = max(
        FLOOR_MULTIPLE * np.percentile(levels, FLOOR_PERCENTILE),
        PEAK_FRACTION * np.percentile(levels, 95),
        MIN_THRESHOLD,
    )

    loud = np.flatnonzero(levels > threshold)
    if loud.size == 0:
        return None

    runs = np.split(loud, np.flatnonzero(np.diff(loud) > MAX_GAP_FRAMES) + 1)
    bursts = [(int(r[0]), int(r[-1]) + 1) for r in runs]
    main = max(range(len(bursts)), key=lambda i: (bursts[i][1] - bursts[i][0], levels[bursts[i][0] : bursts[i][1]].sum()))
    if bursts[main][1] - bursts[main][0] < MIN_RUN_FRAMES:
        return None

    first = last = main
    while (first > 0 and bursts[first][0] - bursts[first - 1][1] <= JOIN_GAP_FRAMES
           and bursts[first - 1][1] - bursts[first - 1][0] >= JOIN_MIN_FRAMES):
        first -= 1
    while (last < len(bursts) - 1 and bursts[last + 1][0] - bursts[last][1] <= JOIN_GAP_FRAMES
           and bursts[last + 1][1] - bursts[last + 1][0] >= JOIN_MIN_FRAMES):
        last += 1

    start = max(bursts[first][0] * FRAME - PAD, 0)
    end = min(bursts[last][1] * FRAME + PAD, len(audio))
    return int(start), int(end)


def trim_silence(audio: np.ndarray) -> np.ndarray:
    """Return audio without the quiet part before the first and after the last stretch of speech.

    Audio with no real stretch of speech is returned unchanged, so a clip the model could have
    read is never turned into nothing.
    """
    span = speech_span(audio)
    return audio if span is None else audio[span[0] : span[1]]
