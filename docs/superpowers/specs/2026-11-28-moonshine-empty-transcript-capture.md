# Capture the audio of empty Moonshine transcripts

The Moonshine server now lives in its own repository, [robotjoosen/wyoming-moonshine](https://github.com/robotjoosen/wyoming-moonshine); this design is kept as the record of why `--save-empty` exists.

Status: built 2026-11-29 (`--save-empty`). The first captures found the cause: a long quiet lead-in made Moonshine return nothing, and `trim.py` now cuts it. Later the same day a real speaker's clips failed the same way and Whisper read them, so the server also gained `--fallback-uri` (see AGENTS.md). Keep the option for future empty turns.

## Why this exists

On 2026-11-28 the Moonshine server (`server.py`, then in `deploy/wyoming-moonshine`) returned an empty transcript for two spoken turns, although the daemon had detected speech in both. One turn had 6.54 s of audio, of which 5.04 s was speech. The other had 1.25 s of audio, of which 0.77 s was speech. The daemon logged `no transcript received, ending the voice session`, the device went back to idle, and the owner had to repeat the command.

The cause is unknown. A test with synthetic clips ruled out low volume, because `moonshine/base` transcribed the same clip correctly at 1% of its original amplitude. Three explanations remain. The audio may not have been English, and Moonshine base is English only. The audio may have been noise or a cough. Or the model may have failed on English speech it should read.

The logs cannot tell these apart, because they never contain audio or words. The capture answers that one question by keeping the audio of empty results so that a person can listen to it.

## When to build it

Check the level of the empty results first. Every request writes one line to the Moonshine service log, with the length, the level, the timing, and the number of characters returned. The numbers below are an example:

```
transcribed 6.54 s of audio (rms 0.031, peak 0.42) in 0.39 s, 0 characters
```

List the recent lines, then compare the lines that ended in `0 characters` with the ones that returned text:

```bash
ssh robotjoosen@rocket 'journalctl --user -u wyoming-moonshine --since "-1d" | grep transcribed'
```

An empty result with an `rms` close to the room's noise level was silence or a cough, and there is nothing to fix. An empty result with an `rms` similar to the lines that returned text, for audio longer than about one second, means the model got speech-level audio and returned nothing. Build the capture when that happens and the owner confirms they spoke English.

The two turns on 2026-11-28 do not meet this test yet. They happened before the server logged `rms` and `peak`, so their levels are unknown.

## Behavior

The capture is an option of the Moonshine server and is off by default.

- **Option.** `--save-empty DIR`. Without it the server saves nothing.
- **What it saves.** The audio of a request that returned an empty transcript and lasted at least 0.3 s. A shorter request is the daemon closing a session, not a lost utterance.
- **File format.** 16 kHz, 16-bit, mono WAV, named `empty-HHMMSS-<seconds>s.wav`, for example `empty-215059-6.54s.wav`.
- **Retention.** The server keeps the 10 newest files and deletes the older ones after each save.
- **Permissions.** It creates the directory with mode 0700 and each file with mode 0600.
- **Logging.** The server adds one line when it saves a file. The line names the file and carries no words.
- **Daemon.** The daemon does not change. It still ends the session when the transcript is empty.

The suggested directory is `~/.local/share/wyoming/moonshine-empty`, next to the other Wyoming data. Do not use `/tmp`.

## Collect a sample

1. Open the unit at `~/.config/systemd/user/wyoming-moonshine.service` and add `--save-empty %h/.local/share/wyoming/moonshine-empty` to the end of the `ExecStart` line.
2. Reload and restart the service.

   ```bash
   ssh robotjoosen@rocket 'systemctl --user daemon-reload && systemctl --user restart wyoming-moonshine'
   ```

3. Wait about 25 seconds for the model to load. The log shows `ready` when it is done.
4. Use the device as usual. When a command gets no answer, the log shows a `saved empty-result audio` line.
5. Copy the files to your computer.

   ```bash
   scp 'robotjoosen@rocket:.local/share/wyoming/moonshine-empty/*.wav' .
   ```

6. When you have what you need, remove the option from the unit, restart the service, and delete the directory.

## Read the result

Listen to each file first, then run it through other models. In the Moonshine virtual environment, `MoonshineOnnxModel(model_name="moonshine/tiny")` gives a second Moonshine opinion. A temporary Whisper instance gives a different engine.

| What you find | What it means | Next step |
| --- | --- | --- |
| Silence, a cough, or room noise | The detector ended a turn that held no speech | Tune the voice detector. The `vad ended` log line shows the noise floor and threshold. |
| Speech in another language | Moonshine base is English only | Use a multilingual engine for those turns, or accept the limit. |
| English speech that every model reads | Only `moonshine/base` fails on it | Try peak normalization before the model, or fall back to `moonshine/tiny` when the result is empty. |
| English speech that only Whisper reads | Moonshine has a gap for this speaker or microphone | Keep Whisper available as a fallback. It is disabled and stopped now, so enabling it again costs memory and CPU. |
| English speech that no model reads | The audio itself is poor | Look at the device microphone and the `auto_gain` setting in the firmware. |

## Privacy

The files are recordings of the owner's voice. They stay on the Pi, in a private directory, and the server keeps only the 10 newest. The option is off by default, and it saves only empty results. Saving every turn would give more evidence but records far more speech, so this design does not do it.

## Out of scope

- Saving audio for turns that returned text.
- Sending audio off the device.
- Changing what the daemon does with an empty transcript. A fallback engine is a separate decision, and the table above lists when it is worth making.

## Implementation notes

The change is about 30 lines of Python in `server.py`. Put the saving and trimming in one function that takes the directory, the audio, and the number of files to keep, so a unit test can check the rule that only the 10 newest files remain. The server has no tests today, so that test would be the first in `deploy/wyoming-moonshine/`.
