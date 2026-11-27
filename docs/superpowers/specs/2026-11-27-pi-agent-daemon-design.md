# Pi agent daemon: one conversation, voice and SSH

Status: draft for approval, 2026-11-27. Nothing is built yet.

## Intent

Run a variant of this driver on a Raspberry Pi as a single long-running
agent with one conversation. The owner reaches it two ways:

- by voice, through the ESPHome device (mic in, speaker out), and
- by typing, over an SSH session to the Pi.

Both doors feed the same context: what was said by voice is known when
typing, and the other way round. The model is Ollama Cloud, because the Pi
cannot run one. The ESPHome API and Wyoming communication stay as they are.

The point of the inbox/outbox split is that the agent no longer belongs to
any one input. Anything that can put a message in the inbox can talk to it,
and replies find their way back to whoever asked.

## Goals

- One agent, one conversation history, many channels (`voice`, `ssh`).
- Reply goes to the channel the message came from.
- Voice exchanges are mirrored, read-only, to attached SSH sessions so the
  owner can follow the shared context from a terminal.
- Runs comfortably on a Pi 4/5 as a single Go binary.
- Chat model is Ollama Cloud.
- Tools from MCP servers can be used by the agent alongside the existing
  native tools (weather, OpenWrt, speedtest).
- The existing HTTP API, ESPHome client, Wyoming STT/TTS, VAD and history
  keep working.

## Non-goals

- No SSH server inside the daemon. SSH is plain `ssh`; a small client
  command talks to the daemon locally.
- No durable inbox. Queued but unanswered messages are lost on restart.
  Conversation history is already persisted and stays that way.
- No separate processes or message broker.
- No Ollama speech (`phonon`) for now. As of Oct 2026 it runs on Apple
  Silicon Macs only and is not documented for Ollama Cloud. No machine to
  host it exists in this setup.
- No proactive agent behaviour (reminders, unprompted speech). The outbox
  makes it possible later; it is not part of this work.
- No multi-user support, no authentication beyond who can reach the socket.

## Anti-goals

- The voice path must not get slower or flakier than today for a normal
  question. Splitting the controller must not stall the ESPHome event loop.
- No second copy of the conversation. SSH and voice must not each keep
  their own history.
- No typed SSH reply is ever spoken aloud by the speaker.

## Constraints

- Pi RAM and SD card: avoid heavy runtimes and frequent small writes.
- Ollama Cloud needs `https://ollama.com` and a bearer API key. The current
  client in `internal/llm/ollama/client.go` hardcodes `http://host:port` and
  sends no auth header.
- Speech-to-text (Whisper) and text-to-speech (Piper) remain Wyoming
  services. They may run on the Pi or on another host; the daemon only needs
  host and port. Ollama speech does not replace Whisper in any case: it is
  text-to-speech only.
- TTS output reaches the device the way it does today: the daemon saves a
  WAV, serves it over the HTTP server, and sends the URL to the ESPHome
  device in the TTS-end command. This is not true audio streaming.
- Existing code style and rules in `AGENTS.md` apply (no ignored errors, no
  `time.Sleep`, `slog`, context cancellation).

## Approaches considered

**A. One daemon, in-process queues (chosen).** The inbox is a Go channel of
messages. One worker goroutine owns the conversation. An outbox routes
replies by origin. Smallest change, best fit for the Pi. Cost: queued
messages are lost on restart. `Inbox` and `Outbox` are defined as
interfaces so B can replace them without touching the agent or adapters.

**B. Same as A with a durable inbox (SQLite or append-only file).**
Survives restarts, gives an audit log and replay. More code and more SD
card writes. Deferred; the interface seam keeps it open.

**C. Separate processes (STT driver, agent, TTS) over a broker.**
Matches the original picture literally and scales out. Too heavy for a
single-user Pi: three processes, a broker, and a lot of plumbing.

**Also considered: adopt Hermes Agent or OpenClaw.** Both share one
session across channels. Rejected: heavier Node/Python runtime, tools would
have to be re-exposed over MCP, and compatibility with an ESPHome voice
adapter was not verified.

The owner chose A.

## Design

### Flow

```
ESPHome mic -> VAD + Whisper -+                          +-> Piper -> WAV URL -> ESPHome speaker
                              +-> INBOX -> agent -> OUTBOX -+
SSH client -> unix socket ----+  (one worker, one history)   +-> SSH client(s)
```

### Messages

- `Message{ID, Origin, Text, Time}` goes into the inbox. `Origin` is
  `voice` or `ssh` plus a session id for `ssh`, so a reply reaches the
  right terminal.
- `Reply{InReplyTo, Origin, Text}` comes out of the outbox.
- A mirror event is emitted for every voice exchange: the transcript and
  the reply text, for attached SSH sessions.

### Agent worker

- Exactly one goroutine reads the inbox, in arrival order. Voice and SSH
  messages never run concurrently, so history stays coherent.
- For each message it runs the existing thinking logic: fetch context from
  the history manager, call the LLM, run tool calls in a loop, produce
  text. The thinking loop in `internal/phases/thinking.go` moves out of the
  controller's call chain and is reused; it is not rewritten.
- The result is recorded in the shared history, with the origin stored on
  each history message (backwards compatible with existing stored files),
  then put on the outbox. The history text shown to the model labels each
  turn `[voice]` or `[ssh]` (legacy entries without an origin stay
  unlabeled), and the SSH and voice hints warn about the other channel's
  turns. Reason: a voice-originated instruction must not look like an owner's
  typed instruction to the SSH thinker, which has every MCP tool.
- A voice question that arrives while an SSH task is running waits. The
  device stays in its thinking state until it is that message's turn.
  Accepted for now.
- Every message has an optional deadline. A voice message's deadline is
  the voice reply timeout. The worker skips a message whose deadline has
  passed before it starts: it is not run, not recorded, not mirrored, not
  spoken. This stops a timed-out voice question from running later behind
  a long SSH task.
- Every message also runs under a per-message timeout, so one hung LLM or
  tool call cannot stop the worker for good. On timeout the reply is the
  existing error response.
- The thinking loop gets a cap on tool-call rounds (8). Hitting it returns
  the existing error response.
- The agent tells the model which channel it is answering with a short
  hint prepended to the context: for voice, "spoken aloud, keep it short,
  plain text, no markdown"; for SSH, "shown in a terminal". Origin is
  stored on history messages but is not shown in the history text.
- Tool access differs per channel. The agent holds one thinker per
  channel, each with its own tool set. Native tools (weather, OpenWrt,
  speedtest) are available to both. SSH gets every MCP tool. Voice gets
  only MCP tools from servers marked `"voice": true` in configuration,
  default false, because anything the microphone hears could otherwise
  trigger a side-effecting tool.

### Outbox routing

- `voice` reply: hand to the voice adapter for TTS and delivery to the
  device.
- `ssh` reply: send to the session that asked. If that session has gone,
  log and drop; the exchange is still in history.
- Every `voice` exchange is also mirrored, read-only and labelled, to all
  attached SSH sessions.
- `ssh` exchanges are not mirrored to the speaker and never spoken.

### Voice adapter (today's controller, narrowed)

- Keeps the ESPHome state machine: listening start, audio, VAD end,
  STT start/end, media-player idle, voice-assistant end.
- Stops calling the LLM and TTS inline. After STT it puts a message in the
  inbox and moves to the thinking phase without blocking the event loop.
- When the reply for that message comes back, it runs TTS and the existing
  reply steps (save WAV, serve URL, TTS-end command), then returns to
  idle once the media player goes idle, as today.
- Replies reach the controller through a channel read in its existing
  `select` loop, so controller state stays single-threaded.
- If no reply arrives within a configurable timeout, the adapter ends the
  voice interaction and returns to idle rather than hanging the device.
- Empty transcript: no inbox message, back to idle, as today.
- A reply for a message other than the one in flight is dropped. The
  adapter remembers the id of the message it is waiting for.
- Existing defect, fixed as part of this work: at HEAD the controller
  passes a nil WAV server to the reply phase, so a voice reply panics when
  it reaches the serve step. The HTTP server is built before the
  controller, handed to it as the WAV server, and given the controller
  afterwards. A test must prove a voice reply reaches the TTS-end command
  with an audio URL.

### SSH channel

- The daemon listens on a unix socket (path configurable, mode 0600, owned
  by the daemon user). Access control is who can reach the socket, which
  is anyone who can SSH in as that user.
- A new subcommand of the binary, `ai-assistant-driver chat`, is the
  client. It connects to the socket, reads lines from the terminal, sends
  them as messages, and prints replies and mirrored voice exchanges.
  Several clients may attach at once.
- The wire format is newline-delimited JSON; exact fields are left to the
  builder.

### LLM: Ollama Cloud

- Configuration changes to a base URL plus an optional API key. The Ollama
  client sends `Authorization: Bearer <key>` and uses https when the URL
  says so. A local Ollama URL keeps working with no key.
- The existing client timeout and request shape stay.

### Tools and MCP

- A new adapter wraps each tool from an MCP server as an `llm.Tool` and
  registers it with the existing `ToolExecutor`. Nothing in the thinking
  loop or the Ollama conversion changes for this.
- Servers are listed in configuration (stdio command or HTTP URL, plus
  environment). At startup the daemon connects to each, lists tools, and
  registers them. A server that fails to connect is logged and skipped,
  not fatal.
- Library: the official `github.com/modelcontextprotocol/go-sdk`. Check the
  current release before pinning.
- `Parameters()` is currently reduced to type, description, enum and
  required when sent to Ollama (`convertToolParams`). Nested objects and
  arrays from MCP schemas lose detail until that conversion is extended.
- Prefer remote HTTP or Go MCP servers on the Pi; Node or Python stdio
  servers cost RAM.
- Each server entry has a `voice` flag (default false). Tool names are
  prefixed with the server name so they cannot collide with native tools
  or each other.

### TTS

- `tts.Synthesizer` stays the contract. Piper over Wyoming remains the
  implementation.
- The sample rate comes from the synthesizer rather than the hardcoded
  22050 Hz in `internal/phases/reply.go`, so a future backend with a
  different rate (for example Ollama speech at 24 kHz) drops in. This is
  the only preparation made for that backend.

### What stays as it is

ESPHome client and reconnect, Wyoming client, VAD, WAV saving and serving,
the HTTP API (TTS trigger, volume), history persistence and summarisation,
native tools, shutdown handling.

## Left to the builder

- Package layout and names for inbox, outbox, agent and adapters.
- Inbox buffer size and what happens when it is full (backpressure versus
  rejecting with a visible message).
- The socket wire protocol fields and how the client renders mirrored voice
  lines.
- Config variable names (keep the existing style), and whether the old
  `LLM_HOST`/`LLM_PORT` pair stays as a fallback.
- Depth of MCP schema conversion in the first version.
- The reply timeout value and the voice error response.
- Tests: table-driven, with the inbox/outbox interfaces faked; a test that
  proves voice and SSH share one history; a test that proves a typed reply
  is never sent to TTS.

## Calls made without the owner (change them if wrong)

- Reply to origin plus read-only mirror of voice to SSH. The owner was
  shown three routing options and did not object to this one.
- Unix socket plus a `chat` subcommand rather than an SSH server in Go.
- Unanswered messages are dropped on restart.
- Origin is stored on each history message and shown as a `[voice]`/`[ssh]` label in the history text.
- A reply timeout returns the device to idle.
- MCP server failures are non-fatal.
- Voice can use only MCP tools from servers flagged `voice: true`; SSH
  can use all. (Security call: the microphone hears anything.)
- The model is told which channel it is answering; replies for voice are
  asked to be short plain text.
- Stale voice messages are skipped, and every message has its own timeout.
- The thinking loop stops after 8 tool-call rounds.
- The broken nil WAV server in the voice reply path is fixed here, not
  left for later.
