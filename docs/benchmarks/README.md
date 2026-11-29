# Voice benchmarks

Recorded runs of [tools/voice-benchmark](../../tools/voice-benchmark/README.md): 12 spoken questions
asked in order of the real device, with the timing of every stage and a check of the audio that came
out of the speaker. Keep the question list unchanged between runs you want to compare.

| Run | What it is |
|---|---|
| [2026-11-29-baseline](./2026-11-29-baseline.md) ([data](./2026-11-29-baseline.json)) | The reference run. Device speaker at 60%, Moonshine `base`, Piper `en_US-hfc_female-medium`, model `gemma4` on Ollama Cloud, `TTS_CHUNKED=true`. |
| [2026-11-29-device-volume-100](./2026-11-29-device-volume-100.md) | A failed run, kept as evidence. Device speaker at 100%: after three replies the device's microphone noise floor rose about fivefold and most questions were not understood. Made with an earlier version of the tool (no `ready` column). Do not compare numbers with it. |

## Baseline in one table

Medians over 12 questions, in milliseconds. A person waits `perceived`.

| Stage | Median | p90 | Max | What it is |
|---|---|---|---|---|
| silence window | 608 | 608 | 608 | `VAD_MIN_SILENCE_MS`: the pause that ends a turn |
| `stt` | 482 | 836 | 867 | Moonshine, after the end of speech |
| `agent` | 456 | 766 | 970 | model calls and tools (the weather tool question was 970) |
| `tts` | 822 | 1489 | 2734 | Piper, first piece; grows with the length of the first sentence |
| `total` / `ready` | 1848 | 2855 | 4059 | end of speech until the first audio is served |
| device: wait for the request | 118 | 173 | 185 | |
| device: download | 14 | 304 | 462 | the Wi-Fi hop; the long replies are the slow ones |
| device: decode and start | 352 | 817 | 998 | |
| `device` (sum) | 528 | 976 | 1171 | |
| **`perceived`** | **3140** | **4240** | **4980** | end of the question until the first sound of the reply |

`perceived` is about `608 + ready + device`. Nine of 12 turns were within the 4000 ms target in the
questions file.

## What the first run showed

- **The audio is correct.** All 12 replies were found on the recording, and after transcribing the
  recording again, at least 70% of the words of every reply were present (the exact text comes from
  the conversation history). Misses are numbers ("1.3" heard as "1.325") and names, as expected from
  the transcriber, not from the device.
- **The daemon is fast; most of the wait is fixed.** `agent` is about 0.5 s for a plain answer.
  The detector's pause (0.6 s) and Piper plus the device (about 1.4 s together) are larger than the
  model. Shortening the pause or speeding up Piper moves `perceived` more than a faster model would.
- **Long answers are slowed by the first piece.** `tts` was 2.7 s for a reply whose first sentence
  was long, because chunking cuts at sentence ends. A first sentence of about 30 characters starts
  sooner.
- **Chunked replies have audible gaps.** Two replies were split into several sounds with pauses of
  1.0 s and 1.8 s between them, which is the known `TTS_CHUNKED` gap. Single-piece replies have none.
- **Recognition is the weak point of the test, not of the device.** Seven of 12 synthetic questions
  were transcribed exactly. "France" became "friend", so questions 1 and 2 got answers about
  "friend"; "Fahrenheit" became "sarin height". A person's voice will differ, so use these numbers
  to compare settings, not to judge recognition.
- **Do not run the device speaker at 100% for the benchmark.** See the failed run above. The speaker
  is currently set to 90% on the device (changed after the baseline); a run at 90% has not been made.

## Known limits of the numbers

- Replies are measured with a laptop microphone near the device, by loudness. A faint start of a reply
  can make `perceived` a few hundred milliseconds too long; a recorded reply is also shorter than the
  synthesized audio because quiet tails fall under the threshold.
- `start` can be negative for a long chunked reply (question 10): the first piece plays while later
  pieces are still being made, so the audio starts before the daemon's `ready` line for the whole reply.
- The model's answers differ between runs, so `agent` and `tts` move a little for the same question.
  Compare medians over the whole set.
- The baseline was made with the daemon `v0.1.0-57-g70f1db0-dirty` plus the change that logs
  `audio fetched by device`, and Moonshine with the trim of quiet lead-in (`trim.py`).
