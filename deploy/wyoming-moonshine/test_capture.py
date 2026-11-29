import os
import stat
import tempfile
import unittest
import wave
from pathlib import Path

from capture import KEEP_FILES, SAMPLE_RATE, save_empty_audio


def pcm_seconds(seconds: float) -> bytes:
    return b"\x01\x00" * int(SAMPLE_RATE * seconds)


class SaveEmptyAudioTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.directory = Path(self.tmp.name) / "empty"

    def test_saves_a_wav_with_private_permissions(self) -> None:
        path = save_empty_audio(self.directory, pcm_seconds(1.5))

        self.assertIsNotNone(path)
        self.assertIn("1.50s", path.name)
        self.assertEqual(stat.S_IMODE(os.stat(path).st_mode), 0o600)
        self.assertEqual(stat.S_IMODE(os.stat(self.directory).st_mode), 0o700)
        with wave.open(str(path), "rb") as wav:
            self.assertEqual(
                (wav.getframerate(), wav.getsampwidth(), wav.getnchannels(), wav.getnframes()),
                (SAMPLE_RATE, 2, 1, int(SAMPLE_RATE * 1.5)),
            )

    def test_ignores_audio_shorter_than_an_utterance(self) -> None:
        self.assertIsNone(save_empty_audio(self.directory, pcm_seconds(0.2)))
        self.assertFalse(self.directory.exists())

    def test_keeps_only_the_newest_files(self) -> None:
        for index in range(KEEP_FILES + 3):
            save_empty_audio(self.directory, pcm_seconds(1.0 + index / 100))

        names = sorted(p.name for p in self.directory.glob("empty-*.wav"))

        self.assertEqual(len(names), KEEP_FILES)
        # The three oldest (1.00 s, 1.01 s, 1.02 s) are gone.
        self.assertTrue(all("1.00s" not in n and "1.01s" not in n and "1.02s" not in n for n in names))


if __name__ == "__main__":
    unittest.main()
