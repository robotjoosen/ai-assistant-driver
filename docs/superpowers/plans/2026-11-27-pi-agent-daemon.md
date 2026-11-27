# Pi Agent Daemon Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One long-running Go daemon with one conversation, reachable by voice (ESPHome) and by SSH, with replies routed back to the channel that asked.

**Architecture:** A new `internal/agent` package holds an inbox, one worker goroutine and an outbox router. The existing controller is narrowed to a voice adapter that puts transcripts in the inbox and speaks replies. A new `internal/chat` package serves a unix socket for SSH sessions. MCP tools are wrapped as `llm.Tool`.

**Tech Stack:** Go 1.24 (`go.mod` floor), `github.com/ollama/ollama/api`, `github.com/modelcontextprotocol/go-sdk`, `github.com/google/uuid`, standard library `net`, `log/slog`.

**Spec:** `docs/superpowers/specs/2026-11-27-pi-agent-daemon-design.md`

Work on a new branch `feature/agent-daemon` cut from `main`. Commit the spec and this plan first.

## Global Constraints

- Runs comfortably on a Pi 4/5 as a single Go binary; `GOOS=linux GOARCH=arm64 go build ./cmd/ai-assistant-driver` must succeed.
- `AGENTS.md` rules apply: no ignored errors (`_ =`), no `time.Sleep()`, `log/slog`, context cancellation, `go fmt`, tests table-driven where several cases.
- Ollama Cloud is `https://ollama.com` with `Authorization: Bearer <key>`; a local Ollama URL must keep working with no key.
- The unix socket is mode 0600.
- TTS reaches the device as a WAV served over HTTP and a URL in the TTS-end command; this is not streaming.
- No durable inbox, no broker, no SSH server in Go, no Ollama speech, no proactive agent behaviour.
- A typed (SSH) reply is never sent to TTS. History is one conversation shared by both channels.
- The voice path must not stall the ESPHome event loop more than it does today.
- Run `go build ./... && go test ./...` at the end of every task; both must pass.

## Review Focus

Inputs and failures the spec implies but its own tests would not reach. Each has a test in the owning task.

1. Ollama Cloud answers 401 or is unreachable: the agent returns the existing error response and the daemon keeps running (Task 3).
2. An SSH client disconnects while its reply is pending: the reply is dropped, the worker carries on (Task 8).
3. A blank SSH line, or a pasted line over 64 KB (the `bufio.Scanner` default limit): blank is ignored, long is accepted up to 1 MiB (Task 8).
4. A stale socket file from a crash, or a second daemon on the same socket: stale is removed, a live one is a clear error and is not hijacked (Task 8).
5. An MCP tool that errors or hangs: an error result for the model, and the call obeys the per-message timeout (Task 9).

## File Structure

- Create `internal/agent/` (`message.go`, `inbox.go`, `router.go`, `agent.go` and tests): types, inbox, router, worker.
- Create `internal/chat/` (`server.go`, `client.go`, `frame.go` and tests): SSH-side unix socket server and client.
- Create `internal/tools/mcp/` (`config.go`, `tool.go`, `connect.go` and tests): MCP adapter.
- Modify `internal/controller/` (`controller.go`, `phases.go`): voice adapter, tests in `controller_test.go`, `fakes_test.go`.
- Modify `internal/tts/` (`interface.go`, `wyoming.go`), `internal/phases/` (`reply.go`, `thinking.go`), `internal/llm/ollama/client.go`, `internal/history/manager.go`, `internal/config/config.go`.
- Modify `cmd/ai-assistant-driver/` (`main.go`, `setup.go`), `.env.example`, `AGENTS.md`.

---

### Task 1: Fix the nil WAV server in the voice reply path

**Files:**
- Modify: `internal/controller/controller.go` (Config), `internal/controller/phases.go:171`
- Modify: `cmd/ai-assistant-driver/main.go`, `cmd/ai-assistant-driver/setup.go` (`newHTTPServer`)
- Create: `internal/controller/fakes_test.go`, `internal/controller/controller_test.go`

**Interfaces:**
- Produces: `controller.Config.WAVServer phases.WAVServer`. `newHTTPServer(cfg *config.Config, synth tts.Synthesizer) *http.Server` returns an unstarted server; `main` calls `httpServer.SetController(ctrl)` then `httpServer.Start()` after the controller exists.
- Produces test fakes in `fakes_test.go`: `fakeSynthesizer{pcm []byte}`, `fakeWAVServer{path string; url string}`, `fakeTranscriber` (implements `stt.Transcriber`, with `text string`, `silence bool`).

- [ ] **Step 1: Write the failing test** `TestController_ReplyServesWAVAndSendsTTSEnd` in `controller_test.go`. Build a `Controller` with `New(Config{TTSSynthesizer: fakeSynthesizer, WAVServer: fakeWAVServer{url: "http://x/a.wav"}, Conversational: {StoragePath: t.TempDir()}}, nil, nil, nil, cmds, nil)` where `cmds` is a buffered `chan esphome.Command`. Set `c.phase = PhaseThinking; c.llmResponse = "hello"`, call `c.handleReplyStart()`. Assert the commands include `CommandTTSEnd` whose payload `esphome.TTSEndPayload.AudioURL == "http://x/a.wav"`, and `c.phase == PhaseIdle`. Today this panics on the nil server.
- [ ] **Step 2: Run it to see it fail:** `go test ./internal/controller -run TestController_ReplyServesWAVAndSendsTTSEnd -v`. Expected: FAIL (compile error for `WAVServer`, then nil-pointer panic once the field exists but is unused).
- [ ] **Step 3: Add the `WAVServer` field and pass it** to `phases.NewReplyPhase` in `handleReplyStart`. Refactor `newHTTPServer` to construct without starting, and reorder `main.go`: create HTTP server, create controller with `WAVServer: httpServer`, then `SetController` and `Start`.
- [ ] **Step 4: Run** `go build ./... && go test ./internal/controller -v`. Expected: PASS.
- [ ] **Step 5: Commit** `fix: pass the HTTP server as WAV server so voice replies do not panic`.

---

### Task 2: TTS returns its audio format

**Files:**
- Modify: `internal/tts/interface.go`, `internal/tts/wyoming.go`, `internal/phases/reply.go`, `internal/controller/controller.go` (`TriggerTTS`)
- Create: `internal/tts/wyoming_test.go`, `internal/phases/reply_test.go`

**Interfaces:**
- Produces: `tts.Audio{PCM []byte; SampleRate, BitDepth, Channels int}`; `Synthesizer.Synthesize(ctx context.Context, text string) (Audio, error)`; `func formatOrDefault(rate, widthBytes, channels int) (sampleRate, bitDepth, channelCount int)` in `wyoming.go`, defaults 22050, 16, 1 when an input is zero.
- Consumes: `fakeSynthesizer` from Task 1 (update it to return `tts.Audio`).

- [ ] **Step 1: Write failing tests.** In `wyoming_test.go`: table test `TestFormatOrDefault` with cases (24000,2,1 → 24000,16,1), (0,0,0 → 22050,16,1), (16000,2,1 → 16000,16,1). In `reply_test.go`: `TestReplyPhase_UsesSynthesizerSampleRate` feeds `tts.Audio{PCM: 4800 bytes (2400 samples), SampleRate: 24000, BitDepth: 16, Channels: 1}` through `ReplyPhase.Run` with a fake WAV server that records the path; assert the saved file size is within 4 bytes of 3244 (44-byte header plus 1600 samples at 16 kHz output) and not near 3526 (what a 22050 assumption would give).
- [ ] **Step 2: Run:** `go test ./internal/tts ./internal/phases -v`. Expected: FAIL (undefined `Audio`, `formatOrDefault`).
- [ ] **Step 3: Change the interface and implementations.** `WyomingSynthesizer.Synthesize` returns `Audio` filled from the audio-start event via `formatOrDefault`. `reply.go` passes `audio.PCM, audio.SampleRate, audio.BitDepth, audio.Channels` to `tts.SaveWAVFile` and loses the hardcoded `22050, 16, 1`. `controller.TriggerTTS` discards the audio value explicitly with a named variable and a log line, not `_ =`.
- [ ] **Step 4: Run** `go build ./... && go test ./... `. Expected: PASS.
- [ ] **Step 5: Commit** `refactor: synthesizer returns audio format instead of a hardcoded rate`.

---

### Task 3: Ollama Cloud client (URL and API key)

**Files:**
- Modify: `internal/llm/ollama/client.go`, `internal/config/config.go`, `cmd/ai-assistant-driver/setup.go` (`newLLMClient`), `.env.example`
- Create: `internal/llm/ollama/client_test.go`
- Modify: `internal/config/config_test.go`

**Interfaces:**
- Produces: `ollama.Config{URL, APIKey, Model, SystemMessage string}` (replaces `Host`/`Port`); `ollama.NewClient(cfg Config) (llm.Client, error)` (error on a bad URL). `config.LLMConfig` gains `URL string env:"LLM_URL"` and `APIKey string env:"LLM_API_KEY"` and `func (c LLMConfig) BaseURL() string`, which returns `URL` when set, else `http://<Host>:<Port>`.

- [ ] **Step 1: Write failing tests.** `client_test.go` with an `httptest.NewServer` answering `POST /api/chat` with `{"message":{"role":"assistant","content":"hi"},"done":true}`: `TestClient_SendsBearerToken` (header `Authorization: Bearer k`), `TestClient_NoAuthHeaderWithoutKey`, `TestClient_UnauthorizedReturnsError` (server answers 401, `Chat` returns a non-nil error and empty text), `TestNewClient_RejectsBadURL`. In `config_test.go`: `TestLLMConfig_BaseURL` table (URL set wins; empty URL builds `http://localhost:11434` from defaults; `https://ollama.com` is kept as is).
- [ ] **Step 2: Run:** `go test ./internal/llm/... ./internal/config -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** `NewClient` parses `URL`, builds the `http.Client` with the existing 120 s timeout and a `RoundTripper` that adds the bearer header only when `APIKey != ""`. `newLLMClient` passes `cfg.LLM.BaseURL()` and `cfg.LLM.APIKey` and returns the new error. Never log the key. Add `LLM_URL` and `LLM_API_KEY` to `.env.example` with a note that `LLM_HOST`/`LLM_PORT` still work when `LLM_URL` is empty.
- [ ] **Step 4: Run** `go build ./... && go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: support Ollama Cloud via LLM_URL and LLM_API_KEY`.

---

### Task 4: History stores the origin

**Files:**
- Modify: `internal/history/manager.go`, `internal/history/manager_test.go`

**Interfaces:**
- Produces: `history.Message.Origin string` (`json:"origin,omitempty"`); `(*ConversationManager).AddMessageFrom(origin, transcript, response string)`; `AddMessage(transcript, response)` stays and calls `AddMessageFrom("", ...)`.

- [ ] **Step 1: Write failing tests** in the existing style: `TestAddMessageFrom_StoresOriginAndPersists` (add one with origin `"voice"`, reload with `NewConversationManager` on the same dir, assert the loaded buffer entry has `Origin == "voice"`), `TestAddMessageFrom_SharedHistoryKeepsOrder` (voice, ssh, voice in sequence, buffer order and origins preserved), `TestLoad_FileWithoutOriginStillLoads` (write the old JSON shape by hand, assert it loads with empty origin).
- [ ] **Step 2: Run:** `go test ./internal/history -v`. Expected: FAIL.
- [ ] **Step 3: Implement** `AddMessageFrom` by moving the body of `AddMessage` into it. Do not change `GetContext`: origin is stored but not shown in the history text (spec).
- [ ] **Step 4: Run** `go test -race ./internal/history`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: record message origin in conversation history`.

---

### Task 5: Thinking phase takes a channel hint and caps tool rounds

**Files:**
- Modify: `internal/phases/thinking.go`, `internal/controller/phases.go` (call site, pass `""` for now)
- Create: `internal/phases/thinking_test.go`

**Interfaces:**
- Produces: `(*ThinkingPhase).Run(ctx context.Context, transcript, hint string) string`; `const MaxToolRounds = 8`.
- The hint is prepended to the conversation context: `hint + "\n\n" + context`, or just the hint when the context is empty; no change when `hint == ""`.

- [ ] **Step 1: Write failing tests** with a fake `llm.Client` recording the context argument and a fake `llm.Tool`: `TestThinkingPhase_PrependsHint` (hint and the history context both reach `Chat`, hint first), `TestThinkingPhase_StopsAfterMaxToolRounds` (the client always answers with an empty string and one tool call; assert the tool ran exactly `MaxToolRounds` times and the result is `ErrorResponse`), `TestThinkingPhase_ToolErrorIsPassedToModel` (a tool returning an error produces `Error: ...` in the next context and the loop continues).
- [ ] **Step 2: Run:** `go test ./internal/phases -v`. Expected: FAIL.
- [ ] **Step 3: Implement** both changes in `thinking.go`. Count rounds in the existing `for len(toolCalls) > 0 && len(response) == 0` loop and return `ErrorResponse` with a warn log when the cap is hit.
- [ ] **Step 4: Run** `go build ./... && go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: channel hint and tool round cap in the thinking phase`.

---

### Task 6: The agent package (inbox, router, worker)

**Files:**
- Create: `internal/agent/message.go`, `inbox.go`, `router.go`, `agent.go`, `agent_test.go`, `router_test.go`, `inbox_test.go`
- Modify: `go.mod` (`github.com/google/uuid` becomes a direct dependency; run `go mod tidy`)

**Interfaces:**
- Produces:
  - `type Channel string`; `ChannelVoice Channel = "voice"`, `ChannelSSH Channel = "ssh"`.
  - `type Origin struct{ Channel Channel; Session string }` with `String() string` (`"voice"`, `"ssh:<session>"`).
  - `type Message struct{ ID string; Origin Origin; Text string; At, Deadline time.Time }` (zero `Deadline` means none); `type Reply struct{ InReplyTo string; Origin Origin; Text string }`; `type Exchange struct{ Message Message; Reply Reply }`.
  - `func NewMessageID() string`; `var ErrInboxFull, ErrNoSink error`.
  - `type Inbox interface{ Put(msg Message) error; Next(ctx context.Context) (Message, error) }`; `func NewChannelInbox(size int) *ChannelInbox` (`Put` never blocks and returns `ErrInboxFull`).
  - `type Sink interface{ Deliver(ctx context.Context, reply Reply) error }`; `type Observer interface{ Observe(ex Exchange) }`; `type Outbox interface{ Send(ctx context.Context, ex Exchange) error }`.
  - `func NewRouter() *Router`; `Register(ch Channel, sink Sink)`; `AddObserver(o Observer)`; `Send` delivers to the sink of `ex.Message.Origin.Channel` (`ErrNoSink` if none) and, only for `ChannelVoice`, calls every observer, even when delivery failed; it returns the delivery error.
  - `type Thinker interface{ Run(ctx context.Context, text, hint string) string }` (`*phases.ThinkingPhase` satisfies it); `type Recorder interface{ AddMessageFrom(origin, transcript, response string) }`.
  - `type Config struct{ Inbox Inbox; Outbox Outbox; Thinkers map[Channel]Thinker; Hints map[Channel]string; Recorder Recorder; MessageTimeout time.Duration }`; `func New(cfg Config) *Agent`; `func (a *Agent) Run(ctx context.Context)` returns when `ctx` is done. Exported `VoiceHint` and `SSHHint` constants hold the hint texts from the spec.
- Worker rules: skip a message whose non-zero `Deadline` has passed (log, no record, no reply); run each message under `context.WithTimeout(ctx, MessageTimeout)` (and its own deadline when earlier); record via `Recorder.AddMessageFrom(origin.String(), text, reply)`; then `Outbox.Send`. A message for a channel with no thinker is logged and dropped.

- [ ] **Step 1: Write failing tests**, with fakes for thinker, recorder, outbox, sink, observer. Names and assertions:
  - `TestChannelInbox_FullReturnsErrInboxFull`, `TestChannelInbox_NextHonoursContext`.
  - `TestRouter_RoutesByOrigin`; `TestRouter_SSHExchangeNeverReachesVoiceSink` (also not observed); `TestRouter_VoiceExchangeIsMirroredToObservers`; `TestRouter_MirrorsEvenWhenVoiceDeliveryFails`; `TestRouter_NoSinkReturnsErrNoSink`.
  - `TestAgent_ProcessesMessagesInOrder` (two messages, one worker, outputs in arrival order, never concurrent: the fake thinker asserts it is not re-entered).
  - `TestAgent_SharesOneHistoryAcrossChannels` (a voice then an SSH message give two `AddMessageFrom` calls on the same recorder with origins `voice` and `ssh:s1`).
  - `TestAgent_UsesChannelThinkerAndHint` (the voice thinker gets `VoiceHint`, the SSH thinker gets `SSHHint`; a thinker is never used for the other channel).
  - `TestAgent_SkipsExpiredMessage` (past `Deadline`: thinker not called, recorder not called, outbox not called).
  - `TestAgent_MessageTimeoutFreesWorker` (first thinker call blocks on `ctx.Done()` with `MessageTimeout` 20 ms; the second message still gets processed).
- [ ] **Step 2: Run:** `go test ./internal/agent -v`. Expected: FAIL (package does not exist).
- [ ] **Step 3: Implement** the types, inbox, router and worker. One goroutine owns the loop. Use `context.WithTimeout`, no `time.Sleep`.
- [ ] **Step 4: Run** `go test -race ./internal/agent`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: agent package with inbox, outbox router and worker`.

---

### Task 7: Controller becomes the voice adapter, and the agent is wired in

**Files:**
- Modify: `internal/controller/controller.go`, `internal/controller/phases.go`, `internal/controller/controller_test.go`
- Modify: `internal/config/config.go`, `cmd/ai-assistant-driver/main.go`, `cmd/ai-assistant-driver/setup.go`, `.env.example`

**Interfaces:**
- Consumes: `agent.Inbox`, `agent.Message`, `agent.Reply`, `agent.NewMessageID` (Task 6); `controller.Config.WAVServer` (Task 1); `ThinkingPhase.Run` (Task 5).
- Produces: `controller.Config` becomes `{STT stt.Transcriber; TTSSynthesizer tts.Synthesizer; WAVServer phases.WAVServer; Inbox agent.Inbox; ReplyTimeout time.Duration; Conversational ConversationalConfig}` (the LLM, history and tool fields move to the agent); `const DefaultReplyTimeout = 3 * time.Minute`; `func (c *Controller) Deliver(ctx context.Context, reply agent.Reply) error` with `var _ agent.Sink = (*Controller)(nil)`. `Deliver` pushes onto a buffered channel that `Run` reads in its existing `select`, so controller state stays single-threaded.
- Behaviour: after STT, a non-empty transcript becomes `agent.Message{ID: NewMessageID(), Origin: {Channel: ChannelVoice}, Text, At: now, Deadline: now+ReplyTimeout}`, `Inbox.Put`, phase `Thinking`, remember the id, return (never blocks on the LLM). `ErrInboxFull` or any `Put` error: send an `ErrorEvent`, emit `CommandVoiceAssistantEnd`, back to idle. `Deliver`ed replies whose `InReplyTo` is not the remembered id, or arriving when the phase is not `Thinking`, are dropped with a log line. A matching reply runs the existing `handleReplyStart` path. A timer set when thinking starts returns the controller to idle and emits `CommandVoiceAssistantEnd` when it fires; stop it when a reply is handled or the phase leaves thinking.
- Config: `VOICE_REPLY_TIMEOUT` (`time.Duration`, default `3m`), `AGENT_MESSAGE_TIMEOUT` (default `2m`).
- `setup.go`: replace `newToolExecutor` with `newNativeTools(cfg *config.Config) []llm.Tool`, which registers weather, OpenWrt and speedtest once and returns `llm.GetTools()`. `main.go` builds, for each channel, an `llm.ToolExecutor` (both get the native tools for now), a `phases.ThinkingPhase`, an `agent.ChannelInbox` (size 16), an `agent.Router` with `Register(ChannelVoice, ctrl)`, and `agent.New(...)` with `Recorder: historyManager`, then `go agent.Run(ctx)`.

- [ ] **Step 1: Write failing tests** in `controller_test.go` using the Task 1 fakes and a fake `agent.Inbox` that records messages. Drive handlers directly (same package), not through `Run`, so `-race` stays clean:
  - `TestController_TranscriptGoesToInbox` (listening, audio with silence, then the inbox has one message with `Origin.Channel == ChannelVoice`, the transcript text and a non-zero `Deadline`; `c.phase == PhaseThinking`).
  - `TestController_EmptyTranscriptDoesNotUseInbox`.
  - `TestController_InboxFullReturnsToIdle` (fake inbox returns `ErrInboxFull`; phase idle; `CommandVoiceAssistantEnd` emitted).
  - `TestController_DeliveredReplyIsSpoken` (extends Task 1: enter thinking via the transcript path, call the handler for a delivered reply with the matching id, assert the TTS-end command with audio URL and phase idle).
  - `TestController_DropsReplyForOtherMessage` (a reply with a different `InReplyTo` produces no commands and leaves the phase thinking).
  - `TestController_ReplyTimeoutReturnsToIdle` (`ReplyTimeout` 10 ms, run `c.Run(ctx)` in a goroutine, wait on the commands channel for `CommandVoiceAssistantEnd`, then a late `Deliver` produces no TTS commands; wait by channel receive with a test timeout, not by sleeping).
- [ ] **Step 2: Run:** `go test ./internal/controller -v`. Expected: FAIL.
- [ ] **Step 3: Implement** the controller changes and the wiring above. Remove the inline `ThinkingPhase` call and `HistoryManager.AddMessage` from `handleThinkingStart` (the agent records history now). Keep `TriggerListening`, `TriggerTTS`, volume and light methods as they are.
- [ ] **Step 4: Run** `go build ./... && go vet ./... && go test -race ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: controller is a voice adapter feeding the agent inbox`.

---

### Task 8: The SSH channel (socket server and `chat` client)

**Files:**
- Create: `internal/chat/frame.go`, `server.go`, `client.go`, `chat_test.go`
- Modify: `cmd/ai-assistant-driver/main.go` (`chat` subcommand, server wiring), `internal/config/config.go`, `.env.example`

**Interfaces:**
- Consumes: `agent.Inbox`, `agent.Message`, `agent.Reply`, `agent.Exchange`, `agent.ErrInboxFull`, `agent.NewMessageID`.
- Produces:
  - `const EnvSocketPath = "CHAT_SOCKET_PATH"`; `func DefaultSocketPath() string` (`$XDG_RUNTIME_DIR/ai-assistant-driver.sock` when set, else `os.TempDir()/ai-assistant-driver-<uid>.sock`).
  - `type Frame struct{ Kind, Text, User string }` as one JSON object per line; kinds `"message"` (client to server, `Text`), `"reply"`, `"voice"` (`User` is what was said, `Text` the answer), `"error"` (server to client).
  - `func NewServer(socketPath string, inbox agent.Inbox) *Server`; `Start(ctx context.Context) error`; `Close() error`; `Deliver(ctx context.Context, reply agent.Reply) error` (the `agent.Sink`, error when the session is gone); `Observe(ex agent.Exchange)` (the `agent.Observer`, sends a `"voice"` frame to every session).
  - `func RunClient(ctx context.Context, socketPath string, in io.Reader, out io.Writer) error`: sends each non-blank input line as a `"message"` frame and prints `agent> <text>`, `[voice] you: <user>` plus `[voice] agent: <text>`, and `error: <text>` lines.
- Rules: session ids are `ssh-<n>`; each session has a buffered outgoing queue (16 frames) so a client that never reads cannot block `Observe` or `Deliver` (excess frames are dropped with a warn log); the socket is created with mode 0600; on `Start`, an existing socket file is removed only if dialing it fails, and a live one returns an error; the read buffer accepts lines up to 1 MiB; a `Put` error becomes an `"error"` frame. Tests use `os.MkdirTemp("", "chat")` for short paths (unix socket paths are limited to about 104 bytes on macOS).

- [ ] **Step 1: Write failing tests** with a real socket and a fake inbox:
  - `TestServer_MessageReachesInboxWithSSHOrigin` (origin channel `ssh`, non-empty session, text equal).
  - `TestServer_ReplyGoesOnlyToAskingSession` (two clients; the reply to client A is not printed by client B).
  - `TestServer_VoiceExchangeIsMirroredToAllSessions`.
  - `TestServer_SocketMode0600`.
  - `TestServer_IgnoresBlankLines`; `TestServer_AcceptsLongLine` (100 KB line reaches the inbox).
  - `TestServer_InboxFullSendsErrorFrame`.
  - `TestServer_DeliverToDisconnectedSessionReturnsError`.
  - `TestServer_SlowClientDoesNotBlockObserve` (a client that never reads; 100 `Observe` calls finish within the test deadline, checked with `select` on a done channel).
  - `TestServer_RemovesStaleSocket` and `TestServer_RefusesLiveSocket`.
  - `TestRunClient_PrintsReplyAndVoiceLines` (client against the server: the output has `agent> ` and `[voice] ` lines).
- [ ] **Step 2: Run:** `go test ./internal/chat -v`. Expected: FAIL.
- [ ] **Step 3: Implement** the server and client. In `main.go`, check `os.Args[1] == "chat"` before `loadConfiguration` (the client must not need ESPHome or LLM variables), read the socket path from `CHAT_SOCKET_PATH` falling back to `DefaultSocketPath()`, and call `RunClient` with `os.Stdin`/`os.Stdout`. For the daemon, add `ChatConfig{SocketPath string env:"CHAT_SOCKET_PATH"}` to the config, start the server, `router.Register(ChannelSSH, chatServer)`, `router.AddObserver(chatServer)`, and add its `Close` to the shutdown manager.
- [ ] **Step 4: Run** `go build ./... && go test -race ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: SSH chat channel over a unix socket`.

---

### Task 9: MCP tools as `llm.Tool`

**Files:**
- Create: `internal/tools/mcp/config.go`, `tool.go`, `connect.go`, `mcp_test.go`
- Modify: `go.mod`, `go.sum` (`go get github.com/modelcontextprotocol/go-sdk`, check the pinned version and any `go` directive bump), `internal/config/config.go`, `cmd/ai-assistant-driver/main.go`, `.env.example`

**Interfaces:**
- Produces:
  - `type ServerConfig struct{ Name, Command string; Args []string; Env map[string]string; URL string; Voice bool }` (JSON field names lowercase).
  - `func ParseServers(raw string) ([]ServerConfig, error)`: empty string returns nil; names must be non-empty and unique; exactly one of `Command` and `URL` per entry.
  - `type Server struct{ Config ServerConfig; Tools []llm.Tool }`; `func Connect(ctx context.Context, cfgs []ServerConfig) (servers []Server, closeAll func())`: connects over stdio (`Command`) or Streamable HTTP (`URL`), lists tools, wraps each; a server that fails to connect or list is logged and skipped.
  - The wrapper implements `llm.Tool`: `Name()` is `<server>_<tool>`, `Description()` the tool description, `Parameters()` the input schema as `map[string]any` (round-tripped through JSON), `Execute(ctx, args)` calls the tool and joins its text content; a result with `IsError` returns an error carrying that text.
- `config.Config.MCPServers string env:"MCP_SERVERS"` (a JSON array). `main.go`: the SSH thinker's executor gets the native tools plus every MCP tool; the voice thinker's executor gets the native tools plus tools only from servers with `Voice == true`.
- Verify SDK names against the pinned version on pkg.go.dev before coding: client construction, `ListTools`, `CallTool`, the command and Streamable HTTP client transports, and the in-memory transport pair used in tests.

- [ ] **Step 1: Write failing tests.** `TestParseServers` table (empty, valid stdio, valid URL, duplicate name, neither command nor URL, both, empty name). With an in-memory server exposing an `echo` tool and a `fail` tool (returns an error result) and a `hang` tool (blocks until its context ends): `TestTool_NameIsPrefixedWithServer`, `TestTool_ParametersIsSchemaMap` (has a `properties` key), `TestTool_ExecuteReturnsText`, `TestTool_ErrorResultBecomesError`, `TestTool_ExecuteHonoursContext` (a 20 ms context cancels the `hang` call and `Execute` returns an error). `TestConnect_SkipsUnreachableServer` (command `/nonexistent`, no panic, empty result, non-nil `closeAll`).
- [ ] **Step 2: Run:** `go test ./internal/tools/mcp -v`. Expected: FAIL.
- [ ] **Step 3: Implement** the package and the wiring. Start the `Connect` call in `main.go` before the agent and defer `closeAll` through the shutdown manager. Log the number of tools per server.
- [ ] **Step 4: Run** `go mod tidy && go build ./... && go test -race ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: wrap MCP server tools as llm tools, voice opt-in per server`.

---

### Task 10: Docs and end-to-end verification

**Files:**
- Modify: `AGENTS.md` (project structure and configuration sections), `.env.example`

- [ ] **Step 1: Update `AGENTS.md`**: add `internal/agent`, `internal/chat`, `internal/tools/mcp` to the project structure; document `LLM_URL`, `LLM_API_KEY`, `VOICE_REPLY_TIMEOUT`, `AGENT_MESSAGE_TIMEOUT`, `CHAT_SOCKET_PATH`, `MCP_SERVERS` (with a JSON example showing `"voice": true`), and the `ai-assistant-driver chat` command. Make sure `.env.example` has every new variable.
- [ ] **Step 2: Run the full checks.** `go fmt ./... && go vet ./... && go test -race ./... && GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/ai-assistant-driver`. Expected: no output from fmt, all tests PASS, the arm64 build succeeds. Run `golangci-lint run` if it is installed.
- [ ] **Step 3: Manual smoke test on real hardware** (record the result in the PR description, do not guess): start the daemon with a real `.env`; in another terminal run `ai-assistant-driver chat`, type a question and see a typed reply that is not spoken; ask a question by voice and hear the reply; confirm the SSH session printed the `[voice]` lines; ask by voice while an SSH question is running and confirm the voice question waits, then is answered or is skipped after `VOICE_REPLY_TIMEOUT`; stop the daemon, start it again, and confirm `chat` reconnects.
- [ ] **Step 4: Commit** `docs: document agent daemon configuration and chat command`.
