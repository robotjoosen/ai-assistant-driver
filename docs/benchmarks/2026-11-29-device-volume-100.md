# Voice benchmark: voice-conversation-v1

Run on 2026-11-29. 12 questions, 3 heard by the daemon.

## Settings

- `LLM_MODEL`: gemma4
- `LLM_URL`: https://ollama.com
- `STT_PORT`: 10301
- `VAD_MIN_SILENCE_MS`: 600
- `TTS_CHUNKED`: true
- `ESP_HOME_NAME`: esphome-web-4de0bc
- `daemon_version`: v0.1.0-57-g70f1db0-dirty
- `piper_voice`: en_US-hfc_female-medium
- `stt_model`: moonshine/base
- Mac output volume for `say`: 55; device speaker volume during the run: 1.0
- Voice for the questions: Samantha

## What the columns mean

- `stt`, `agent`, `tts`, `total`: the daemon's own `voice timing` line. `total` runs from the end of speech until the TTS-end command is sent.
- `silence`: the end-of-speech pause the detector waits for (`VAD_MIN_SILENCE_MS`).
- `device`: what is left of the time between the end of the spoken question and the first sound of the reply, after `silence` and `total`. It covers the device fetching the audio and starting to play it.
- `perceived`: from the end of the spoken question to the first sound of the reply, measured on the recording.
- `match`: how many of the reply's words the recording contains when transcribed again (1.00 means all).

## Per question (milliseconds)

| # | kind | stt | agent | tts | total | device | perceived | reply audio (s) | match | path |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | fact | 579 | 463 | 523 | 1567 | 1165 | 3340 | 2.46 / 2.06 | 1.0 | model |
| 2 | context | 585 | 441 | 770 | 1798 | 3534 | 5940 | 3.46 / 2.64 | 1.0 | model |
| 3 | tool-direct | 319 | 408 | 621 | 1349 | 3303 | 5260 | 2.71 / 1.98 | 0.83 | direct tool |
| 4 | tool | not heard | | | | | | | | |
| 5 | long | not heard | | | | | | | | |
| 6 | fact | not heard | | | | | | | | |
| 7 | list | not heard | | | | | | | | |
| 8 | fact | not heard | | | | | | | | |
| 9 | open | not heard | | | | | | | | |
| 10 | fact | not heard | | | | | | | | |
| 11 | short | not heard | | | | | | | | |
| 12 | context | not heard | | | | | | | | |

## Summary (milliseconds)

| metric | n | min | median | p90 | max | target | within target |
|---|---|---|---|---|---|---|---|
| stt_ms | 3 | 319 | 579 | 585 | 585 | 500 | 1/3 |
| agent_ms | 3 | 408 | 441 | 463 | 463 | 1500 | 3/3 |
| tts_ms | 3 | 523 | 621 | 770 | 770 | 1000 | 3/3 |
| total_ms | 3 | 1349 | 1567 | 1798 | 1798 | 2500 | 3/3 |
| device_ms | 3 | 1165 | 3303 | 3534 | 3534 | 1000 | 0/3 |
| perceived_ms | 3 | 3340 | 5260 | 5940 | 5940 | 4000 | 1/3 |

## Audio check

- Replies found on the recording: 3 of 12.
- Replies whose words are at least 70% present after transcribing the recording: 3 of 3.

| # | reply text (from the history) | transcribed from the recording | match | rms | peak |
|---|---|---|---|---|---|
| 1 | The capital of France is Paris. | The capital of France is Paris. | 1.0 | 0.4571 | 1.0 |
| 2 | Approximately 2.1 million people live in Paris. | Approximately 2.1 million people live in Paris. | 1.0 | 0.3991 | 1.0 |
| 3 | Volume is 100 percent, not muted. | Volume is 100% not muted. | 0.83 | 0.3876 | 1.0 |
