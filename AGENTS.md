# AGENTS.md - AI Assistant Driver

## Overview

This is a Go application that bridges speech-to-text tools (Whisper, Coqui) with ESPHome Voice Assistant. It handles audio processing, VAD (Voice Activity Detection), and communication with ESPHome devices.

It runs as a daemon around an inbox/outbox agent: the voice channel (ESPHome) and the SSH chat
channel (a unix socket plus the `ai-assistant-driver chat` client) share one conversation. The LLM
is Ollama (local, or Ollama Cloud via `LLM_URL` and `LLM_API_KEY`); extra tools come from MCP
servers. Design: [docs/superpowers/specs/2026-11-27-pi-agent-daemon-design.md](./docs/superpowers/specs/2026-11-27-pi-agent-daemon-design.md).

Requires Go 1.25 or newer (`go 1.25.0` in `go.mod`).

---

## Build, Lint & Test Commands

### Building

```bash
# Build the application
go build -o bin/ai-assistant-driver ./cmd/ai-assistant-driver

# Build for different platforms
GOOS=linux GOARCH=arm64 go build -o bin/ai-assistant-driver-linux-arm64 ./cmd/ai-assistant-driver
GOOS=linux GOARCH=amd64 go build -o bin/ai-assistant-driver-linux-amd64 ./cmd/ai-assistant-driver
```

### Testing

```bash
# Run all tests
go test ./...

# Run all tests with verbose output
go test -v ./...

# Run tests for a specific package
go test -v ./internal/...

# Run a single test by name
go test -v -run TestFunctionName ./...

# Run tests with coverage
go test -v -cover ./...

# Run tests matching a pattern
go test -v -run "Test.*Audio" ./...
```

### Linting & Formatting

```bash
# Format code (run before committing)
go fmt ./...

# Run go vet
go vet ./...

# Run golint (if installed)
golangci-lint run

# Run all linters (if golangci-lint is configured)
golangci-lint run ./...

# Check for unused dependencies
go mod tidy
```

### Development

```bash
# Run the application
go run ./cmd/ai-assistant-driver

# Run with configuration file
go run ./cmd/ai-assistant-driver --config config.yaml

# Get dependencies
go mod download
```

---

## Code Style Guidelines

### General Principles

- Write clear, readable code over clever code
- Keep functions small and focused (single responsibility)
- Use meaningful names that reveal intent
- Handle errors explicitly, never ignore them

### Naming Conventions

**Variables & Functions:**
- Use `camelCase` for variable and function names
- Use `PascalCase` for exported (public) functions and types
- Use `snake_case` for file names and package names
- Avoid abbreviations unless widely understood (e.g., `ctx`, `req`, `resp`)
- Be descriptive: `audioBuffer` not `buf`, `voiceDetected` not `vd`

**Types:**
- Use descriptive type names: `AudioProcessor` not `AP`
- Add `er` suffix for interfaces: `Reader`, `Processor`, `Handler`
- Use specific types over generic ones when possible

**Constants:**
- Use `PascalCase` for exported constants
- Use `camelCase` for unexported constants
- Group related constants: `const ( AudioSampleRate = 16000 ... )`

### Imports

**Organization (in order):**
1. Standard library packages
2. Third-party packages
3. Internal/own packages

Within each group, use alphabetical ordering. Use blank lines between groups.

```go
import (
    "context"
    "fmt"
    "time"

    "github.com/google/uuid"
    "github.com/kr/text"

    "github.com/robotjoosen/ai-assistant-driver/internal/audio"
    "github.com/robotjoosen/ai-assistant-driver/internal/config"
)
```

### Formatting

- Run `go fmt` before committing
- Use automatic formatting (no manual alignment)
- Maximum line length: 100 characters (soft limit)
- Add trailing commas in composite literals
- Use short declarations (`:=`) when possible, explicit types when clarity demands

### Error Handling

- Always handle errors explicitly: `if err != nil { return ..., err }`
- Wrap errors with context: `return nil, fmt.Errorf("failed to process audio: %w", err)`
- Use sentinel errors for known conditions: `var ErrNotFound = errors.New("not found")`
- Avoid `panic()` except for truly unrecoverable conditions
- Log errors with appropriate level before returning when meaningful
- **NEVER ignore errors using `_ =` or empty assignments** - always handle or log them
- **NEVER use `time.Sleep()` for delays** - use context cancellation, channels, or proper synchronization instead

```go
// Good
if err := processAudio(data); err != nil {
    return fmt.Errorf("processing audio frame: %w", err)
}

// Bad - ignoring error
processAudio(data)

// Bad - vague error
if err := processAudio(data); err != nil {
    return err
}
```

### Types & Structs

- Use structs for data containers; prefer composition over inheritance
- Use interfaces to define contracts, not concrete types
- Use pointers (`*Type`) for large structs or when mutation is needed
- Use value types for small, immutable data
- Embed types for composition: `type MyType struct { OtherType }`

### Concurrency

- Use `context.Context` for cancellation and timeouts
- Use channels for communication between goroutines
- Use `sync.WaitGroup` for coordinating multiple goroutines
- Protect shared state with `sync.Mutex` or use mutex-free patterns
- Always close channels from the sender side
- Use `select` with `default` to avoid blocking

### Logging

- Use standard library `log/slog` for structured logging
- Include relevant context in log entries
- Use appropriate log levels: `Debug` for development, `Info` for normal operation, `Warn` for recoverable issues, `Error` for failures
- Avoid logging sensitive data (API keys, passwords, audio content)

### Configuration

- Use a configuration struct that can be loaded from files (YAML, JSON)
- Support environment variable overrides where appropriate
- Validate configuration at startup
- Use sensible defaults with clear documentation

### Testing

- Write tests for all exported functions and important internal logic
- Use table-driven tests for multiple test cases
- Test edge cases and error conditions
- Use descriptive test names: `TestAudioProcessor_RejectsInvalidSampleRate`
- Keep test files in the same package with `_test` suffix
- Use subtests for related test cases

```go
func TestAudioProcessor_RejectsInvalidSampleRate(t *testing.T) {
    tests := []struct {
        name      string
        sampleRate int
        wantErr   bool
    }{
        {"valid_rate_16000", 16000, false},
        {"valid_rate_48000", 48000, false},
        {"invalid_rate_0", 0, true},
        {"invalid_rate_negative", -1, true},
    }
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            p, err := NewAudioProcessor(tt.sampleRate)
            if (err != nil) != tt.wantErr {
                t.Errorf("NewAudioProcessor() error = %v, wantErr %v", err, tt.wantErr)
            }
        })
    }
}
```

### Documentation

- Document all exported functions and types with doc comments
- Use complete sentences in documentation
- Include usage examples for complex functions
- Comment non-obvious code decisions

---

## Project Structure

```
.
├── cmd/
│   └── ai-assistant-driver/   # Main application entry point
├── docs/benchmarks/           # Recorded voice benchmark runs and what they showed
├── internal/
│   ├── agent/                 # Inbox/outbox agent and channel router
│   ├── chat/                  # SSH chat channel: unix socket server and `chat` client
│   ├── config/                # Configuration handling
│   ├── esphome/               # ESPHome device client
│   ├── tools/
│   │   └── mcp/               # MCP servers wrapped as LLM tools
│   └── whisper/               # Speech to text bridge
├── pkg/                       # Reusable packages (if any)
├── testdata/                  # Test fixtures and data
├── tools/
│   └── voice-benchmark/       # Speaks 12 fixed questions to the device and measures the round trip
├── .env.example               # Example environment variables
├── go.mod
├── go.sum
└── Makefile                   # Common build tasks (if present)
```

---

## Wyoming Protocol

This project uses the [Wyoming Protocol](./docs/wyoming.md) for communication with faster-whisper and other voice services.

For speech-to-text, `STT_HOST` and `STT_PORT` can point at `wyoming-faster-whisper` (the default
port 10300) or at the [Moonshine server](https://github.com/robotjoosen/wyoming-moonshine) (its own
repository), which answers the same protocol. Moonshine takes about 0.3 s for a short command on a Raspberry Pi 5 where Whisper takes
1.2 s, because its cost grows with the length of the audio and Whisper always encodes a 30 s
window. It is English only. Install it in a virtual environment (`pip install
useful-moonshine-onnx wyoming`), run `server.py --uri tcp://127.0.0.1:10301 --model
moonshine/base`, and set `STT_PORT=10301`. Its log carries timing and audio levels, never the
transcript. Add `--fallback-uri tcp://127.0.0.1:10300` (with `wyoming-faster-whisper` running) to
make it ask Whisper when Moonshine returns nothing for a clip that holds speech; that costs about
1.4 s on those turns only, and clips without speech are not sent, because Whisper invents words for
noise.

## ESPHOME RPC

This project uses [rpc](./docs/esphome/api.proto) for communication with ESPHOME.

### Configuration

The Wyoming service can be configured with the following environment variables:

- `WYOMING_HOST` - Wyoming server host (default: "localhost")
- `WYOMING_PORT` - Wyoming server port (default: 10300)
- `WYOMING_LANGUAGE` - Language for transcription (default: "en")

---

## Agent Daemon Configuration

Variables are read from the environment or a `.env` file (see `.env.example`). `LLM_MODEL` and
one of `ESP_HOME_ADDRESS` or `ESP_HOME_NAME` are required.

| Variable | Default | Meaning |
|---|---|---|
| `ESP_HOME_ADDRESS` | empty | `host:port` of the device's native API. |
| `ESP_HOME_NAME` | empty | The device's node name (the mDNS instance of `_esphomelib._tcp`). The daemon listens for the device's mDNS announcements: it connects as soon as the device appears and follows an address change, so no DHCP reservation is needed. Needs multicast to reach the host (same LAN). A timed retry stays as the fallback and slows to 30 s when a name is set (0.5 s to 5 s without one); with only a name, the daemon waits for the first announcement. |
| `LLM_URL` | empty | Base URL of the Ollama API. Takes precedence over `LLM_HOST`/`LLM_PORT`. For Ollama Cloud use `https://ollama.com`. |
| `LLM_API_KEY` | empty | API key sent to the LLM endpoint (needed for Ollama Cloud). |
| `LLM_HOST` / `LLM_PORT` | `localhost` / `11434` | Used only when `LLM_URL` is empty. |
| `LLM_MODEL` | none (required) | Model name. |
| `LLM_THINK` | unset | `false` turns off a reasoning model's thinking phase (faster, applies to all channels); `true` turns it on. Unset leaves it to the model. Setting it on a model without thinking support can make Ollama return an error. |
| `LLM_KEEP_ALIVE` | unset | How long Ollama keeps the model loaded after a request, e.g. `30m`. Unset uses the server default. |
| `TTS_CHUNKED` | `false` | Experimental. Speaks a voice reply, and a chat reply spoken with `/speak`, sentence by sentence: the first sentence is handed to the device while the rest is synthesized and queued behind it (ESPHome enqueue command). The first piece is about 30 characters or more so speech starts early, the rest about 60. Replies that make only one piece are spoken as one file. `voice timing` `tts_ms` then covers only the first piece. If the player runs dry between pieces there is an audible gap. |
| `VOICE_REPLY_TIMEOUT` | `3m` | How long the voice channel waits for the agent's reply. It also bounds the listening phase, so a device that drops off mid-sentence does not leave the session stuck. |
| `VOICE_PLAYBACK_TIMEOUT` | `30s` | How long to wait for the media player to report idle after the audio should have finished playing, before ending the voice session anyway. The length of all audio queued so far is added, so a long or chunked reply is not cut off. |
| `WEATHER_LATITUDE` / `WEATHER_LONGITUDE` | unset | Home location for the weather tool. Unset, the tool looks the location up from the public IP on first use; a failed lookup is an error and is tried again on the next call. |
| `TTS_HTTP_HOST` / `TTS_HTTP_PORT` | see `.env.example` | Address the device uses to fetch reply audio. The server listens on all interfaces and serves only `/api/tts/audio/` (see [docs/openapi.yaml](./docs/openapi.yaml)); it has no control routes. |
| `SPEAK_QUEUE_TIMEOUT` | `30s` | How long a chat reply waits to be spoken while the device is busy before it is dropped. |
| `AGENT_MESSAGE_TIMEOUT` | `2m` | Upper bound for the agent to handle one message, on any channel. |
| `CHAT_SOCKET_PATH` | see below | Unix socket the daemon listens on and `chat` connects to. |
| `MCP_SERVERS` | empty (no servers) | JSON array of MCP servers, see below. |

### SSH chat (`ai-assistant-driver chat`)

Log in to the machine that runs the daemon and run `ai-assistant-driver chat`. Each line you type
is sent to the agent and the typed reply is printed. Nothing is spoken unless the session opted in:
type `/speak on` (and `/speak off` to stop) or start with `ai-assistant-driver chat --speak`. While
it is on, replies are also played on the device as announcements; they are queued while the device
is busy and dropped after `SPEAK_QUEUE_TIMEOUT` (default 30 s). Each session decides for itself;
the daemon confirms with a `* speak: on` or `* speak: off` line. Voice exchanges appear in
the session as `[voice] you: ...` and `[voice] agent: ...` lines. The client exits when the daemon
closes the connection; run it again once the daemon is back.

`chat` is interactive: it reads lines from the terminal. Piping input
(`echo hi | ai-assistant-driver chat`) exits at EOF without waiting for the reply, so scripted use
is not supported. A message is limited to 1 MiB once encoded; a longer one gets an
`error: message too long` line and the daemon closes the session.

`CHAT_SOCKET_PATH` defaults to `$XDG_RUNTIME_DIR/ai-assistant-driver.sock` when that variable is
set, else a per-uid file in the OS temp dir. A daemon run as a system service usually has no
`XDG_RUNTIME_DIR` while an SSH login does, so the two would not find each other. Set
`CHAT_SOCKET_PATH` to the same explicit path for the daemon and for the `chat` client, for example
a path in a directory only that user can access. The temp-dir fallback is not safe on a shared
machine.

### MCP servers

`MCP_SERVERS` is a JSON array. Each entry has a unique `name` and exactly one of `command`
(stdio subprocess, with optional `args` and `env`) or `url` (Streamable HTTP). `ServerConfig`
supports no custom headers, so for stdio servers pass secrets through `env`; never put secrets in
a URL query (error text is redacted, but do not rely on it). A stdio server gets only a minimal
environment (`PATH`, `HOME`, `LANG`, `LC_ALL`, `TMPDIR`, `USER`, `LOGNAME`, `SHELL`, `TERM`) plus
its own `env` entries; the daemon's other variables (`LLM_API_KEY`, `MCP_SERVERS`, ...) are not
inherited, so each secret is given only to the server that needs it.

```json
[
  {"name": "files", "command": "npx", "args": ["-y", "some-mcp-server"], "env": {"TOKEN": "..."}},
  {"name": "home", "url": "http://localhost:9000/mcp", "voice": true}
]
```

Tools are exposed to the model as `<server>_<tool>`, e.g. `home_turn_on_light`.

Tool availability per channel:

- SSH can use all MCP tools.
- Voice can use only MCP tools from servers with `"voice": true` (default `false`). Anything the
  microphone hears could otherwise trigger a side-effecting tool.
- The control tools (`set_volume`, `get_volume`, `set_light`, `control_speaker`) are spoken
  directly: their result is the reply, and the model is not asked to word it, which saves a model
  call of about 0.4 to 0.8 s. If one fails, or a call to another tool is in the same round, the
  model words the results as usual.
- Native tools (weather, network, speedtest, `set_volume`, `get_volume`, `set_light`,
  `control_speaker`) are available to both. Weather covers the home location only. The network
  tools (`get_router_clients`, `get_router_network_status`) report the daemon host's own view: its
  ARP table, interfaces, traffic, Wi-Fi and DHCP leases, not the router's. Reverse lookups of
  neighbour names stop after 2 s each. The speedtest downloads up to 25 MB from
  speed.cloudflare.com and stops after 10 s, timing from the response headers.
- `remember` and `forget` (both channels) keep facts across conversations. The rolling summary is
  rewritten every 10 turns and loses older facts; a remembered fact stays as written until
  forgotten. Facts are stored in `conversation_history.json` under `HISTORY_STORAGE_PATH` and
  listed with their id and channel (`#3 [voice] ...`) in every prompt, so they cost prompt
  length: at most 50 facts of 500 characters each. Anything the microphone hears can add a fact,
  and an SSH session sees it labelled `[voice]`.
- When an MCP tool has the same name as a tool registered earlier, the first one wins and a warning
  is logged. Native tools are registered first.
  `set_volume` takes `level` (0 to 100) or `change` (`up` or `down`, one 5% step on the sample
  firmware); `get_volume` reports the volume and mute state the device last sent. Both fail with
  an error when the device has not sent its media player state yet. `set_light` takes `phase`
  (`idle` by default, or `listening`, `thinking`, `reply`), `color` (`#RRGGBB`), `brightness` (0 to 100) and `on`. The sample firmware keeps one virtual light per
  phase (Idle light, Listening light, Thinking light, Reply light) and shows the matching one on
  its status LED. ESPHome stores their state in flash, so a colour survives device reboots and
  daemon restarts. Listening and thinking pulse, so their brightness is fixed; the error and timer
  colours stay in the firmware. The daemon finds the lights by those entity names, so renaming one
  in the firmware breaks the tool. Changing the firmware means flashing it again (OTA works).
  `control_speaker` takes `action`: `stop`, `mute` or `unmute`. Mute keeps the volume
  (`get_volume` reports it). `stop` also drops the rest of a chunked reply. There is no pause: the
  device plays everything as an announcement, ESPHome cannot pause an announcement, and a pause
  command makes the player report paused instead of idle until a play command, so the daemon would
  never see playback end.

## Voice device button

The sample firmware (`docs/esphome/device.config.yaml`, built for ESPHome 2026.8) uses the IO0
button as a conversation key. Press once to start listening; after each spoken reply the device
listens again, until a turn gets no speech (no reply) or you press IO0 again to stop. The wake word
still starts a single question and answer. The +/- buttons are not wired to anything yet. The
display is optional: drawing is skipped when it is not attached.

## Latency tuning

### Reading the timing logs

All timing lines are `Info` level and carry ids, channel names, counts and millisecond durations
(keys ending in `_ms`), never transcript or reply text.

- `voice timing`: one line per spoken voice exchange, written when the TTS-end command is sent.
  - `stt_ms`: Whisper time. Audio is streamed while the user speaks, so this is the wait for the
    transcript after the end of speech.
  - `agent_ms`: from putting the message in the inbox until the reply arrives: inbox wait, LLM
    calls and tool runs.
  - `tts_ms`: from the reply arriving until the TTS-end command is sent: Piper synthesis and the
    WAV write.
  - `total_ms`: from the end of speech until the TTS-end command is sent.
  - Not included: the end-of-speech silence window (`VAD_MIN_SILENCE_MS`, which passes before
    `total_ms` starts) and the device's own fetch and playback start (after `total_ms` ends).
- `agent timing`: one line per message the agent handles, on any channel. `queue_ms` is the time
  the message waited in the inbox (a long wait means the single worker was busy with an earlier
  message), `think_ms` is the thinking phase.
- `llm call`: one line per model request. `round` is 0 for the first call, then 1, 2, ... after
  each tool batch. `tool_calls` is the number of tool calls the model asked for, `has_text` says
  whether it returned text.
- `tool batch`: one line per tool run. `round` matches the `llm call` that requested it, `count`
  is the number of tools run.
- `audio fetched by device`: one line per audio file the device downloads from the daemon, written
  when the download ends. `duration_ms` is the download time; the line's time minus `duration_ms`
  is when the device asked. The gap from `serving audio` to that moment is the device's reaction time.
- `vad ended`: one line per voice turn when the voice detector ends it. `reason` is `silence` (a
  pause of `VAD_MIN_SILENCE_MS`), `max_speech` (20 s) or `no_speech` (8 s without hearing speech),
  next to `audio_ms`, `speech_ms`, `silent_ms`, `noise_floor` and `threshold`. A `no_speech` turn
  with `speech_ms=0` that still has a transcript means the noise floor was too high to hear it.

### Measuring the whole round trip

[tools/voice-benchmark](./tools/voice-benchmark/README.md) speaks a fixed list of questions to the
real device with the Mac's `say`, records the room, and joins the daemon log, the conversation
history and the recording. It reports `perceived` (the end of the question to the first sound of the
reply) and checks the audio by transcribing the recording again. Use it to compare settings; the
reference run and its numbers are in [docs/benchmarks](./docs/benchmarks/README.md). Do not set the
device speaker to 100% while it runs: that made the device's microphone noisy.

### Knobs to try

The values below are starting points to try, not measured benchmarks. Defaults are unchanged.

| Knob | Current default | Starting value to try | Notes |
|---|---|---|---|
| `VAD_MIN_SILENCE_MS` | `1000` | `600` | A pause this long ends the turn, measured in real audio time (the device sends 18.75 ms chunks, not 32 ms ones). Shorter ends the turn sooner but cuts off slow speakers. Try `500` if `600` feels slow. |
| Whisper model (`wyoming-faster-whisper`) | set when that service is started | `--model tiny.en --compute-type int8 --language en` | Whisper always encodes a 30 s window, so on a Pi 5 it takes about 1.2 s even for one second of speech; no setting changes that. `tiny.en` is as fast as `tiny-int8` and more accurate. `base.en` takes about 2.6 s. A different engine, whose cost grows with the audio length, is the only way to go faster. |
| Speech engine | `wyoming-faster-whisper` | Moonshine `base` ([wyoming-moonshine](https://github.com/robotjoosen/wyoming-moonshine)) | About 0.3 s for a short command against 1.2 s for Whisper (measured on a Pi 5: 0.28 to 0.39 s for 1.4 to 2.8 s of speech, 0.72 s for 4 s). `moonshine/tiny` is faster (0.17 to 0.42 s) but misheard "Set" as "Said". It can return an empty transcript for audio that is not English speech. |
| Piper voice | set when that service is started | a medium or low quality voice | Low is faster to synthesize, at lower quality. |
| Ollama Cloud model (`LLM_MODEL`) | none (required) | a small, fast model | It must support tool calling. List models with `https://ollama.com/api/tags`; capabilities vary by model. |
| `LLM_SYSTEM_MESSAGE` | empty | keep it short | Voice replies already get a hint asking for short answers. |

Measure first: run a few typical exchanges and read `voice timing` to see which stage dominates,
using `agent timing`, `llm call` and `tool batch` to split the agent share. Then change one knob
at a time and compare against the same questions, so you know which change helped.

## Known limitations

- While the agent is thinking, a device-side stop request is ignored until the reply arrives or
  `VOICE_REPLY_TIMEOUT` passes. A stop request while listening ends the session.
- An MCP server whose session is gone is reconnected on the next call to one of its tools. A call
  refused because the session was already closed is retried once. A call in flight when the server
  exits is not retried, because the server may have run it; the model gets an error saying so.
- History is shared between the voice and SSH channels. Spoken content can be read by the SSH
  thinker (turns are labelled `[voice]` and the SSH hint warns against acting on them), and typed
  content can be repeated aloud if someone near the speaker asks for it (turns are labelled
  `[ssh]`). A model may still follow an injected instruction: labels reduce but do not remove this
  risk.
- Unanswered inbox messages are lost on restart (no durable inbox).
- Ollama speech is not used (Linux support pending, not available on Ollama Cloud as of Oct 2026).
  Piper and the speech-to-text service still run as Wyoming services on the Pi or elsewhere.
- Moonshine is English only and brittle: on 2026-11-29 it returned an empty transcript for clips
  that held clear speech, both for a real speaker and for synthetic speech. Whisper tiny.en read the
  same clips correctly. Two defences are in [wyoming-moonshine](https://github.com/robotjoosen/wyoming-moonshine): `trim.py` cuts the quiet
  lead-in and tail and the short blips the device leaves before the speech (its chime), anchoring on
  the longest burst of sound (this recovered every saved clip that held speech), and `--fallback-uri`
  asks Whisper for what is still empty. Which blips trip Moonshine is not fully understood. A turn
  can still end empty when the clip holds no speech. `--save-empty DIR` keeps the audio of every
  clip Moonshine returned nothing for (the 10 newest) so they can be listened to and replayed; see the
  [capture design](./docs/superpowers/specs/2026-11-28-moonshine-empty-transcript-capture.md).

---

## Common Tasks

### Adding a new package

1. Create directory under `internal/` or `pkg/`
2. Add package documentation
3. Create `_test.go` file for tests
4. Run `go mod tidy`

### Running integration tests

```bash
go test -v -tags=integration ./...
```

### Building release binaries

```bash
goreleaser build --clean --snapshot --output dist/
```
