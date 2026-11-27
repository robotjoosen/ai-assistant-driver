package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testDeadline bounds every wait so a broken worker fails the test instead of hanging it.
const testDeadline = 5 * time.Second

type thinkCall struct {
	text string
	hint string
}

// fakeThinker records calls and fails the test if it is re-entered.
type fakeThinker struct {
	t       *testing.T
	active  atomic.Int32
	mu      sync.Mutex
	calls   []thinkCall
	respond func(ctx context.Context, text string) string
}

func (f *fakeThinker) Run(ctx context.Context, text, hint string) string {
	if f.active.Add(1) != 1 {
		f.t.Error("thinker re-entered: messages ran concurrently")
	}
	defer f.active.Add(-1)

	f.mu.Lock()
	f.calls = append(f.calls, thinkCall{text: text, hint: hint})
	f.mu.Unlock()

	if f.respond != nil {
		return f.respond(ctx, text)
	}
	return "re: " + text
}

func (f *fakeThinker) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type recordCall struct {
	origin, transcript, response string
}

type fakeRecorder struct {
	mu    sync.Mutex
	calls []recordCall
}

func (r *fakeRecorder) AddMessageFrom(origin, transcript, response string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordCall{origin, transcript, response})
}

func (r *fakeRecorder) snapshot() []recordCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordCall(nil), r.calls...)
}

// fakeOutbox publishes every sent exchange on a channel so tests can wait for it.
type fakeOutbox struct {
	sent chan Exchange
}

func newFakeOutbox() *fakeOutbox {
	return &fakeOutbox{sent: make(chan Exchange, 16)}
}

func (o *fakeOutbox) Send(_ context.Context, ex Exchange) error {
	o.sent <- ex
	return nil
}

func (o *fakeOutbox) next(t *testing.T) Exchange {
	t.Helper()
	select {
	case ex := <-o.sent:
		return ex
	case <-time.After(testDeadline):
		t.Fatal("timed out waiting for an exchange")
		return Exchange{}
	}
}

type harness struct {
	inbox    *ChannelInbox
	outbox   *fakeOutbox
	recorder *fakeRecorder
	voice    *fakeThinker
	ssh      *fakeThinker
	done     chan struct{}
	stop     context.CancelFunc
}

func startAgent(t *testing.T, timeout time.Duration) *harness {
	t.Helper()
	h := &harness{
		inbox:    NewChannelInbox(16),
		outbox:   newFakeOutbox(),
		recorder: &fakeRecorder{},
		voice:    &fakeThinker{t: t},
		ssh:      &fakeThinker{t: t},
		done:     make(chan struct{}),
	}
	a := New(Config{
		Inbox:          h.inbox,
		Outbox:         h.outbox,
		Thinkers:       map[Channel]Thinker{ChannelVoice: h.voice, ChannelSSH: h.ssh},
		Hints:          map[Channel]string{ChannelVoice: VoiceHint, ChannelSSH: SSHHint},
		Recorder:       h.recorder,
		MessageTimeout: timeout,
	})

	ctx, cancel := context.WithCancel(context.Background())
	h.stop = cancel
	go func() {
		defer close(h.done)
		a.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(testDeadline):
			t.Error("Run did not return after cancel")
		}
	})
	return h
}

func (h *harness) put(t *testing.T, msg Message) {
	t.Helper()
	if err := h.inbox.Put(msg); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
}

func TestAgent_ProcessesMessagesInOrder(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "first"})
	h.put(t, Message{ID: "2", Origin: voiceOrigin, Text: "second"})

	first, second := h.outbox.next(t), h.outbox.next(t)
	if first.Reply.Text != "re: first" || second.Reply.Text != "re: second" {
		t.Fatalf("replies = %q, %q, want first then second", first.Reply.Text, second.Reply.Text)
	}
	if first.Reply.InReplyTo != "1" || second.Reply.InReplyTo != "2" {
		t.Fatalf("InReplyTo = %q, %q, want 1 and 2", first.Reply.InReplyTo, second.Reply.InReplyTo)
	}
}

func TestAgent_SharesOneHistoryAcrossChannels(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "spoken"})
	h.put(t, Message{ID: "2", Origin: sshOrigin, Text: "typed"})
	h.outbox.next(t)
	h.outbox.next(t)

	got := h.recorder.snapshot()
	want := []recordCall{
		{"voice", "spoken", "re: spoken"},
		{"ssh:s1", "typed", "re: typed"},
	}
	if len(got) != len(want) {
		t.Fatalf("recorded %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestAgent_UsesChannelThinkerAndHint(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "spoken"})
	h.put(t, Message{ID: "2", Origin: sshOrigin, Text: "typed"})
	h.outbox.next(t)
	h.outbox.next(t)

	if len(h.voice.calls) != 1 || h.voice.calls[0] != (thinkCall{"spoken", VoiceHint}) {
		t.Errorf("voice thinker calls = %v, want one spoken call with VoiceHint", h.voice.calls)
	}
	if len(h.ssh.calls) != 1 || h.ssh.calls[0] != (thinkCall{"typed", SSHHint}) {
		t.Errorf("ssh thinker calls = %v, want one typed call with SSHHint", h.ssh.calls)
	}
}

func TestAgent_UsesSpeakHintWhenSpeakRequested(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: sshOrigin, Text: "typed", Speak: true})
	h.outbox.next(t)

	if len(h.ssh.calls) != 1 || h.ssh.calls[0] != (thinkCall{"typed", SpeakHint}) {
		t.Errorf("ssh thinker calls = %v, want one typed call with SpeakHint", h.ssh.calls)
	}
}

func TestAgent_CopiesSpeakToReply(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: sshOrigin, Text: "spoken please", Speak: true})
	h.put(t, Message{ID: "2", Origin: sshOrigin, Text: "quiet"})

	first, second := h.outbox.next(t), h.outbox.next(t)
	if !first.Reply.Speak || second.Reply.Speak {
		t.Errorf("Reply.Speak = %v, %v, want true then false", first.Reply.Speak, second.Reply.Speak)
	}
}

func TestAgent_SkipsExpiredMessage(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "stale", Deadline: time.Now().Add(-time.Minute)})
	// The live message is processed after the stale one, so once it is out the stale one was handled.
	h.put(t, Message{ID: "2", Origin: voiceOrigin, Text: "live"})

	ex := h.outbox.next(t)
	if ex.Message.ID != "2" {
		t.Fatalf("first exchange is message %q, want 2", ex.Message.ID)
	}
	if n := h.voice.callCount(); n != 1 {
		t.Errorf("thinker called %d times, want 1", n)
	}
	if got := h.recorder.snapshot(); len(got) != 1 || got[0].transcript != "live" {
		t.Errorf("recorded %v, want only the live message", got)
	}
	select {
	case ex := <-h.outbox.sent:
		t.Errorf("unexpected extra exchange %v", ex)
	default:
	}
}

func TestAgent_MessageTimeoutFreesWorker(t *testing.T) {
	h := startAgent(t, 20*time.Millisecond)
	h.voice.respond = func(ctx context.Context, text string) string {
		if text == "hang" {
			<-ctx.Done()
			return "timed out"
		}
		return "re: " + text
	}
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "hang"})
	h.put(t, Message{ID: "2", Origin: voiceOrigin, Text: "next"})

	first, second := h.outbox.next(t), h.outbox.next(t)
	if first.Reply.Text != "timed out" || second.Reply.Text != "re: next" {
		t.Fatalf("replies = %q, %q, want timed out then re: next", first.Reply.Text, second.Reply.Text)
	}
}

func TestAgent_MessageDeadlineShortensTimeout(t *testing.T) {
	// The timeout is far above the 5 s wait for a reply, so only the message
	// deadline can produce one in time; 200 ms leaves room for a slow dequeue.
	h := startAgent(t, 30*time.Second)
	h.voice.respond = func(ctx context.Context, text string) string {
		<-ctx.Done()
		return "timed out"
	}
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "q", Deadline: time.Now().Add(200 * time.Millisecond)})

	if ex := h.outbox.next(t); ex.Reply.Text != "timed out" {
		t.Fatalf("reply = %q, want timed out", ex.Reply.Text)
	}
}

func TestAgent_DropsMessageWithoutThinker(t *testing.T) {
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: Origin{Channel: "unknown"}, Text: "lost"})
	h.put(t, Message{ID: "2", Origin: voiceOrigin, Text: "kept"})

	if ex := h.outbox.next(t); ex.Message.ID != "2" {
		t.Fatalf("first exchange is message %q, want 2", ex.Message.ID)
	}
	if got := h.recorder.snapshot(); len(got) != 1 {
		t.Errorf("recorded %v, want only the kept message", got)
	}
}

// syncBuffer lets a test read captured log output while the worker may still write.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// captureLogs routes the default slog logger into a buffer until the test ends.
// Call it before startAgent so the logger is restored only after the worker stopped.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()

	buf := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return buf
}

// logLines returns the captured log records whose message is msg.
func logLines(t *testing.T, buf *syncBuffer, msg string) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		if record["msg"] == msg {
			lines = append(lines, record)
		}
	}

	return lines
}

// requireNonNegativeInt fails unless record[key] is a whole number >= 0.
func requireNonNegativeInt(t *testing.T, record map[string]any, key string) {
	t.Helper()

	value, ok := record[key].(float64)
	if !ok || value < 0 || value != math.Trunc(value) {
		t.Fatalf("%s = %v in %v, want an integer >= 0", key, record[key], record)
	}
}

func TestAgent_LogsTimingPerHandledMessage(t *testing.T) {
	buf := captureLogs(t)
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "secret words", At: time.Now()})
	h.outbox.next(t)

	lines := logLines(t, buf, "agent timing")
	if len(lines) != 1 {
		t.Fatalf("got %d agent timing lines, want 1", len(lines))
	}
	line := lines[0]
	if line["message_id"] != "1" || line["channel"] != "voice" {
		t.Errorf("message_id = %v, channel = %v, want 1 and voice", line["message_id"], line["channel"])
	}
	requireNonNegativeInt(t, line, "queue_ms")
	requireNonNegativeInt(t, line, "think_ms")
	if strings.Contains(buf.String(), "secret words") {
		t.Error("log output contains the message text")
	}
}

func TestAgent_ExpiredMessageLogsNoTiming(t *testing.T) {
	buf := captureLogs(t)
	h := startAgent(t, testDeadline)
	h.put(t, Message{ID: "1", Origin: voiceOrigin, Text: "stale", Deadline: time.Now().Add(-time.Minute)})
	h.put(t, Message{ID: "2", Origin: voiceOrigin, Text: "live"})
	h.outbox.next(t)

	lines := logLines(t, buf, "agent timing")
	if len(lines) != 1 || lines[0]["message_id"] != "2" {
		t.Fatalf("agent timing lines = %v, want only one for message 2", lines)
	}
}
