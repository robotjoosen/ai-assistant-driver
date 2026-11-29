import unittest

import numpy as np

from trim import PAD, SAMPLE_RATE, speech_span, trim_silence


def hiss(seconds: float, level: float = 0.001) -> np.ndarray:
    rng = np.random.default_rng(1)
    return (rng.standard_normal(int(SAMPLE_RATE * seconds)) * level).astype(np.float32)


def burst(seconds: float, level: float = 0.02) -> np.ndarray:
    return hiss(seconds, level)


class TrimSilenceTest(unittest.TestCase):
    def test_cuts_the_lead_in_and_tail_but_keeps_padding(self) -> None:
        audio = np.concatenate([hiss(1.2), burst(1.0), hiss(1.0)])

        trimmed = trim_silence(audio)

        speech = SAMPLE_RATE
        # The speech plus a pad on each side, give or take one 20 ms frame.
        self.assertAlmostEqual(len(trimmed), speech + 2 * PAD, delta=SAMPLE_RATE // 25)
        self.assertLess(len(trimmed), len(audio))

    def test_ignores_a_short_blip_before_the_speech(self) -> None:
        # The device's chime tail: 100 ms of sound, then a second of hiss, then the speech.
        audio = np.concatenate([burst(0.1), hiss(1.2), burst(1.0), hiss(0.5)])

        trimmed = trim_silence(audio)

        self.assertAlmostEqual(len(trimmed), SAMPLE_RATE + 2 * PAD, delta=SAMPLE_RATE // 25)

    def test_keeps_speech_with_a_pause_inside(self) -> None:
        audio = np.concatenate([hiss(1.0), burst(0.8), hiss(0.15), burst(0.8), hiss(1.0)])

        trimmed = trim_silence(audio)

        self.assertGreaterEqual(len(trimmed), int(1.75 * SAMPLE_RATE))

    def test_a_cluster_of_blips_before_the_speech_is_cut(self) -> None:
        # Chime tail and clicks: three 150 ms sounds 300 ms apart, then a second of quiet, then speech.
        blips = np.concatenate([burst(0.15), hiss(0.3), burst(0.15), hiss(0.3), burst(0.15), hiss(1.0)])
        audio = np.concatenate([blips, burst(1.0), hiss(0.5)])

        trimmed = trim_silence(audio)

        self.assertAlmostEqual(len(trimmed), SAMPLE_RATE + 2 * PAD, delta=SAMPLE_RATE // 25)

    def test_a_loud_blip_does_not_outweigh_quiet_speech(self) -> None:
        audio = np.concatenate([burst(0.1, 0.3), hiss(1.2), burst(1.5, 0.02), hiss(0.5)])

        trimmed = trim_silence(audio)

        self.assertLess(len(trimmed), len(audio) - SAMPLE_RATE // 2)

    def test_a_hiss_ramp_before_the_speech_is_cut(self) -> None:
        # Hiss that rises to 4x the floor, as on the device, must not count as speech.
        audio = np.concatenate([hiss(0.6, 0.0005), hiss(1.0, 0.003), burst(1.0, 0.03), hiss(0.5, 0.0005)])

        trimmed = trim_silence(audio)

        self.assertAlmostEqual(len(trimmed), SAMPLE_RATE + 2 * PAD, delta=SAMPLE_RATE // 25)

    def test_leaves_audio_with_no_speech_unchanged(self) -> None:
        audio = hiss(2.0)

        self.assertIs(trim_silence(audio), audio)

    def test_leaves_audio_that_is_all_speech_whole(self) -> None:
        audio = burst(1.5)

        self.assertEqual(len(trim_silence(audio)), len(audio))

    def test_leaves_clips_shorter_than_one_frame_unchanged(self) -> None:
        audio = hiss(0.01)

        self.assertIs(trim_silence(audio), audio)

    def test_speech_span_marks_the_speech_with_padding(self) -> None:
        audio = np.concatenate([hiss(1.2), burst(1.0), hiss(1.0)])

        start, end = speech_span(audio)

        self.assertAlmostEqual(end - start, SAMPLE_RATE + 2 * PAD, delta=SAMPLE_RATE // 25)

    def test_speech_span_is_none_without_speech(self) -> None:
        self.assertIsNone(speech_span(hiss(2.0)))
        self.assertIsNone(speech_span(hiss(0.01)))


if __name__ == "__main__":
    unittest.main()
