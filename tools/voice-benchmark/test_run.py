import datetime as dt
import re
import sys
import types
import unittest
from unittest import mock

import run


def entry(msg, **fields):
    return {"t": dt.datetime(2026, 11, 29, 10, 0, 0), "msg": msg, **fields}


class ParseTest(unittest.TestCase):
    def test_parse_line_reads_time_message_and_fields(self):
        line = 'time=2026-11-29T10:16:26.858+01:00 level=INFO msg="voice timing" stt_ms=444 agent_ms=486 text="a b"'
        parsed = run.parse_line(line)
        self.assertEqual(parsed["msg"], "voice timing")
        self.assertEqual(parsed["stt_ms"], "444")
        self.assertEqual(parsed["text"], "a b")
        self.assertEqual(parsed["t"].microsecond, 858000)

    def test_parse_line_ignores_other_text(self):
        self.assertIsNone(run.parse_line("Stopped ai-assistant-driver.service"))

    def test_recall_counts_expected_words_found(self):
        self.assertEqual(run.recall("the volume is sixty per cent", "Volume is 60 percent"), 3 / 5)
        self.assertEqual(run.recall("", "anything"), 1.0)
        self.assertEqual(run.recall("one two", "two"), 0.5)


class TurnTest(unittest.TestCase):
    def test_summarize_turn_collects_timings_and_playback_overhead(self):
        t0 = dt.datetime(2026, 11, 29, 10, 0, 0)
        entries = [
            {"t": t0, "msg": "voice assistant start request received"},
            {"t": t0, "msg": "vad ended", "reason": "silence", "audio_ms": "3000", "speech_ms": "1500", "silent_ms": "608"},
            {"t": t0, "msg": "transcription received", "text": "What time is it?"},
            {"t": t0, "msg": "llm call", "round": "0", "duration_ms": "480", "tool_calls": "0"},
            {"t": t0 + dt.timedelta(milliseconds=900), "msg": "serving audio"},
            {"t": t0 + dt.timedelta(milliseconds=1500), "msg": "audio fetched by device", "duration_ms": "100"},
            {"t": t0, "msg": "synthesized audio", "pcm_size": "88200", "sample_rate": "22050"},
            {"t": t0, "msg": "voice timing", "stt_ms": "300", "agent_ms": "480", "tts_ms": "600", "total_ms": "1400"},
            {"t": t0 + dt.timedelta(seconds=3), "msg": "media player idle, cleaning up TTS file"},
        ]
        turn = run.summarize_turn(entries)
        self.assertEqual(turn["total_ms"], 1400)
        self.assertEqual(turn["ready_ms"], 900)
        self.assertEqual(turn["fetch_wait_ms"], 500)  # served at 900, fetch began at 1400
        self.assertEqual(turn["fetched_ms"], 100)
        self.assertEqual(turn["tts_audio_s"], 2.0)
        # the idle came 3 s after the TTS-end command and the audio is 2 s long
        self.assertEqual(turn["playback_overhead_ms"], 1000)

    def test_match_turns_skips_extra_sessions(self):
        questions = [{"text": "What is the capital of France?"}, {"text": "Tell me a short joke."}]
        turns = [{"heard": ""}, {"heard": "What is the capital of France?"}, {"heard": "Tell me a short joke"}]
        matched = run.match_turns(questions, turns)
        self.assertIs(matched[0], turns[1])
        self.assertIs(matched[1], turns[2])

    def test_match_turns_marks_an_unheard_question(self):
        self.assertEqual(run.match_turns([{"text": "Spell the word banana."}], [{"no_transcript": True}]), [None])


class DeviceAddressTest(unittest.TestCase):
    def fake_ssh(self, config):
        def ssh(host, command, check=True):
            grep = re.search(r"grep -E '(.*?)'", command)
            if grep and "config.env" in command:
                return "".join(line + "\n" for line in config if re.match(grep[1], line))
            return ""
        return ssh

    def test_the_configured_device_address_is_used(self):
        config = ["LLM_MODEL=small", "ESP_HOME_ADDRESS=10.0.0.7:6053"]
        with mock.patch.object(run, "ssh", self.fake_ssh(config)):
            settings = run.collect_settings("host")
        self.assertEqual(run.device_address(None, settings), "10.0.0.7:6053")

    def test_the_flag_wins_over_the_configured_address(self):
        self.assertEqual(run.device_address("10.0.0.9:6053", {"ESP_HOME_ADDRESS": "10.0.0.7:6053"}), "10.0.0.9:6053")

    def test_no_address_fails_instead_of_guessing_one(self):
        with self.assertRaises(SystemExit) as raised:
            run.device_address(None, {"ESP_HOME_NAME": "voice"})
        self.assertIn("ESP_HOME_ADDRESS", str(raised.exception))


class MediaPlayerInfo:
    key = 7


class MediaPlayerEntityState:
    def __init__(self, volume):
        self.volume = volume


class FakeClient:
    """Stands in for aioesphomeapi.APIClient; `state` is what the device reports, or None."""

    def __init__(self, state):
        self.state, self.commands, self.disconnected = state, [], False

    async def connect(self, login):
        pass

    async def list_entities_services(self):
        return [MediaPlayerInfo()], []

    def subscribe_states(self, callback):
        if self.state is not None:
            callback(self.state)

    def media_player_command(self, key, volume):
        self.commands.append(volume)

    async def disconnect(self):
        self.disconnected = True


class DeviceVolumeTest(unittest.TestCase):
    def set_volume(self, client, level, **kwargs):
        api = types.SimpleNamespace(APIClient=lambda host, port, password: client)
        with mock.patch.dict(sys.modules, {"aioesphomeapi": api}), \
                mock.patch("asyncio.sleep", mock.AsyncMock()):
            return run.set_device_volume("10.0.0.7:6053", level, **kwargs)

    def test_returns_the_previous_volume_and_sets_the_new_one(self):
        client = FakeClient(MediaPlayerEntityState(0.4))
        self.assertEqual(self.set_volume(client, 0.7), 0.4)
        self.assertEqual(client.commands, [0.7])

    def test_refuses_to_change_the_volume_when_the_previous_one_is_unknown(self):
        client = FakeClient(None)
        with self.assertRaises(RuntimeError):
            self.set_volume(client, 0.7)
        self.assertEqual(client.commands, [])
        self.assertTrue(client.disconnected)

    def test_restoring_sets_the_volume_even_when_no_state_arrives(self):
        client = FakeClient(None)
        self.set_volume(client, 0.4, restoring=True)
        self.assertEqual(client.commands, [0.4])


class AudioTest(unittest.TestCase):
    def seg(self, start, end, text):
        return {"start_s": start, "end_s": end, "text": text}

    def test_match_audio_pairs_question_and_following_reply_by_time(self):
        segments = [
            self.seg(1.0, 1.7, "Ok, now do."),
            self.seg(3.0, 4.0, "Scald a word banana"),  # misheard on the recording, still the question
            self.seg(4.5, 4.7, ""),  # a chime, too short to be a reply
            self.seg(6.0, 8.0, "The capital of France is Paris."),
            self.seg(12.0, 12.7, "Okay, nabu."),
            self.seg(14.0, 15.0, "Tell me a short joke."),
            self.seg(16.0, 20.0, ""),  # a reply the transcriber could not read is still a reply
        ]
        asked = [{"wake_s": 1.0, "question_s": 3.0}, {"wake_s": 12.0, "question_s": 14.0}]
        found = run.match_audio(asked, segments)
        self.assertEqual(found[0]["question"]["end_s"], 4.0)
        self.assertEqual(found[0]["reply"]["start_s"], 6.0)
        self.assertEqual(found[1]["question"]["end_s"], 15.0)
        self.assertEqual(found[1]["reply"]["start_s"], 16.0)
        self.assertEqual(len(found[0]["replies"]), 1)

    def test_match_audio_keeps_every_sound_of_a_chunked_reply(self):
        segments = [
            self.seg(1.0, 1.7, "Ok, now do."), self.seg(3.0, 4.0, "question"),
            self.seg(6.0, 9.0, "first sentence"), self.seg(11.0, 14.0, "second sentence"),
        ]
        found = run.match_audio([{"wake_s": 1.0, "question_s": 3.0}], segments)[0]
        self.assertEqual([r["text"] for r in found["replies"]], ["first sentence", "second sentence"])

    def test_match_audio_handles_a_wake_phrase_that_ran_into_the_question(self):
        segments = [
            self.seg(1.0, 4.6, "Okay, Nadu. How loud is the speaker?"),
            self.seg(8.0, 10.0, "Volume is 60 percent."),
        ]
        found = run.match_audio([{"wake_s": 1.0, "question_s": 2.5}], segments)[0]
        self.assertEqual(found["question"]["end_s"], 4.6)
        self.assertEqual(found["reply"]["start_s"], 8.0)

    def test_a_reply_that_sounds_like_the_wake_phrase_stays_a_reply(self):
        segments = [
            self.seg(1.0, 1.7, "Ok, now do."), self.seg(3.0, 4.0, "What is the weather?"),
            self.seg(6.0, 8.0, "Okay, nine degrees and cloudy."),
            self.seg(12.0, 12.7, "Okay, nabu."), self.seg(14.0, 15.0, "Tell me a short joke."),
            self.seg(16.0, 20.0, "Why did the chicken cross the road?"),
        ]
        asked = [{"wake_s": 1.0, "question_s": 3.0}, {"wake_s": 12.0, "question_s": 14.0}]
        found = run.match_audio(asked, segments)
        self.assertEqual(found[0]["question"]["start_s"], 3.0)
        self.assertEqual([r["start_s"] for r in found[0]["replies"]], [6.0])
        self.assertEqual(found[1]["question"]["start_s"], 14.0)
        self.assertEqual(found[1]["reply"]["start_s"], 16.0)

    def test_match_audio_does_not_take_the_next_wake_phrase_as_a_reply(self):
        segments = [
            self.seg(1.0, 1.7, "Ok, now do."), self.seg(3.0, 4.0, "question"),
            self.seg(9.0, 9.7, "Ok navu."), self.seg(11.0, 12.0, "question two"),
        ]
        asked = [{"wake_s": 1.0, "question_s": 3.0}, {"wake_s": 9.0, "question_s": 11.0}]
        found = run.match_audio(asked, segments)
        self.assertIsNone(found[0]["reply"])

    def test_match_audio_leaves_missing_turns_empty(self):
        found = run.match_audio([{"wake_s": 10.0, "question_s": 12.0}], [self.seg(0, 2, "noise")])[0]
        self.assertIsNone(found["question"])

    def test_stats(self):
        self.assertEqual(run.stats([100, 200, None, 300])["median"], 200)


if __name__ == "__main__":
    unittest.main()
