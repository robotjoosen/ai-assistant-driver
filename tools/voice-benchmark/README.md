# Voice benchmark

Measures the whole voice round trip on the real device: a fixed list of spoken questions goes in, and
for each one you get the timing of every stage and a check that the reply sounds as it should.
Use it to compare settings (model, speech engine, voice, chunked speech, detector) with the same
questions each time.

## How it works

For each question in [questions.json](./questions.json) the script:

1. says the wake phrase and then the question with the Mac's `say` (same voice every run),
2. records the room with the Mac microphone the whole time,
3. waits until the daemon has finished the reply and the device has stopped playing it.

Afterwards it joins three sources:

| Source | What it gives |
|---|---|
| Daemon log on the host | speech detection, the transcript, model call times, speech-synthesis time, the `voice timing` line, when the player went idle |
| Conversation history on the host | the exact reply text |
| The recording, transcribed segment by segment with Moonshine | what the speaker really said and when it started |

The recording is the only source that includes the device itself, so it is what tells you the real
delay between the end of a question and the first sound of the reply. It is deleted after the run
(it contains the room's sound); pass `--keep-audio` to keep it.

## Requirements

- A Mac with `say`, `ffmpeg` and microphone access for the terminal or app that runs the script.
- `ssh` access to the host that runs the daemon (default `robotjoosen@rocket`), with the Moonshine
  virtual environment at `~/wyoming/wyoming-moonshine/.venv` (used to transcribe the recording).
- The device and the Mac in the same room, close enough that the Mac microphone hears the speaker.
- For `--device-volume`: run the script with the Python that has `aioesphomeapi`, for example the
  ESPHome install: `/opt/homebrew/Cellar/esphome/*/libexec/bin/python`.

## Run it

```bash
/opt/homebrew/Cellar/esphome/*/libexec/bin/python tools/voice-benchmark/run.py \
  --name 2026-11-29-baseline
```

- `--name` names the output files in `docs/benchmarks/` (`<name>.md` and `<name>.json`).
- `--device-volume` sets the speaker volume (0 to 1) for the run and puts it back afterwards. Leave
  it out to test at the volume the device already has. Do not use 1.0: on 2026-11-29 a run at full
  volume made the device's microphone noise floor rise about fivefold after three turns, and most
  questions were then not understood (see `docs/benchmarks/2026-11-29-device-volume-100.md`).
  The device's address comes from `--device host:port`, else from `ESP_HOME_ADDRESS` in the
  daemon's `config.env`. With neither, the run stops before it starts.
- `--mic-gain-db` (default 12) adds gain to the recording, so a reply at the normal volume can still
  be transcribed.
- `--mac-volume` sets the level of the spoken questions (default 55). The Mac volume is restored.
- Run it in a quiet room. Loud sounds near the device make results unreliable.
- A run takes about 5 to 6 minutes for 12 questions and speaks out loud.

To compare settings, change one thing on the host (restart the service that needs it), run again
under a new `--name`, and compare the two reports. The settings in effect are written at the top of
every report.

## What the numbers mean

All times are milliseconds.

| Column | Meaning |
|---|---|
| `stt` | time to get the transcript after the end of speech (`voice timing`) |
| `agent` | from the transcript reaching the agent to the reply: model calls and tools |
| `tts` | from the reply arriving until the TTS-end command is sent (first piece only with `TTS_CHUNKED`) |
| `total` | from the end of speech until the TTS-end command is sent |
| `ready` | from the end of the silence window until the first audio file is served to the device |
| `wait`, `fetch`, `start` | the device's share, in order: until it asks for the file, the download (`audio fetched by device` log line), and what remains (decoding and starting the speaker) |
| `silence` | the pause the detector waits for before it ends a turn (`VAD_MIN_SILENCE_MS`, about 600) |
| `device` | `perceived` minus `silence` minus `ready`: `wait` plus `fetch` plus `start` |
| `perceived` | from the end of the spoken question to the first sound of the reply, on the recording |
| `reply audio` | length of the synthesized audio / length of the sound found on the recording |
| `match` | share of the reply's words found again when the recording is transcribed |

`perceived` is what a person waits. It is about `silence + ready + device`.

The targets in `questions.json` are first checks taken loosely from the figures in `AGENTS.md`, not
requirements. Change them as you learn what is normal.

## Limits to keep in mind

- The questions are spoken by a synthetic voice, not a person, and by a laptop speaker. Results
  compare settings well but are not a measure of real-world recognition.
- Segments are found by loudness. A very quiet reply, or a device chime joined to a reply, can shift
  `perceived` by a few hundred milliseconds. Read outliers against the recording with `--keep-audio`.
- Each question starts with the wake word, so this exercises the single question and answer path.
  The conversation key (button) loop was checked by hand and is not part of this run.
- The model's answers differ between runs, so reply length and `agent` vary a little for the same
  question. Compare medians, not single turns.
- The weather and volume questions call tools. Their `agent` time includes the tool.

To rebuild a report from its saved data without running anything (for example after changing the
scoring or the targets):

```bash
python3 tools/voice-benchmark/run.py --rerender --name 2026-11-29-baseline
```

The recorded runs and what they showed are in [docs/benchmarks](../../docs/benchmarks/README.md).

## Tests

```bash
cd tools/voice-benchmark && python3 -m unittest test_run
```
