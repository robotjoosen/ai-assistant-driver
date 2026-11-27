# Chat replies played on the ESPHome device

Status: approved by the owner on 2026-11-27. Amends the earlier agent-daemon design, which said a typed (SSH) reply is never spoken: it is now spoken when the session opts in.

## Intent

Let a reply to a message typed in `ai-assistant-driver chat` also be played aloud on the ESPHome device, outside a voice session.

## Proven on the real device

Asking the device's media player to play a WAV URL (ESPHome `MediaPlayerCommandRequest` with `media_url` and `announcement = true`, the mechanism Home Assistant uses for announcements) works with the current firmware: the device fetches the file from the daemon's HTTP server, plays it (ANNOUNCING then IDLE) and no voice-assistant session is needed.

## Design

- **Opt-in per chat session.** Inside `chat`, `/speak on` and `/speak off` toggle it; `chat --speak` starts with it on. Default off. State lives on the server per session; each message carries the flag.
- **Mechanism.** A reply to a message with the flag set is delivered to its terminal as before AND handed to a speaker. The speaker synthesizes it with the same Piper and WAV steps as a voice reply, serves it from the HTTP server, and sends the device a play-media announcement command. Cleanup runs when the media player reports idle, or after the playback timeout, as for voice replies. No voice-assistant start/end events are sent for announcements.
- **Style.** While speaking is on the agent receives a hint to answer in short plain text suitable for both the terminal and speech.
- **Busy device.** Announcements are queued (small bounded queue) and start only when the voice adapter is idle with no pending playback. An announcement still waiting after the queue timeout (default 30 s) is dropped and logged. A wake word during an announcement ends it, as for any playback.
- **Unchanged.** Voice questions are answered by voice only; voice exchanges are still mirrored to attached chat sessions; chat replies are never spoken unless the session opted in.

## Non-goals

No speaking of replies from other sources; no per-message override beyond the session toggle; no streaming of audio; failures after an announcement was queued are logged, not reported back to the terminal.

## Constraints

Controller state stays single-threaded; agent worker never blocks on the speaker; no secrets or reply text in logs beyond what voice replies already log; AGENTS.md rules apply.
