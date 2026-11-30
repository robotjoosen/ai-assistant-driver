package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
)

const testDeadline = 5 * time.Second

type fakeInbox struct {
	messages chan agent.Message
	err      error
}

func newFakeInbox() *fakeInbox {
	return &fakeInbox{messages: make(chan agent.Message, 16)}
}

func (f *fakeInbox) Put(msg agent.Message) error {
	if f.err != nil {
		return f.err
	}
	f.messages <- msg

	return nil
}

func (f *fakeInbox) Next(ctx context.Context) (agent.Message, error) {
	select {
	case msg := <-f.messages:
		return msg, nil
	case <-ctx.Done():
		return agent.Message{}, ctx.Err()
	}
}

func (f *fakeInbox) receive(t *testing.T) agent.Message {
	t.Helper()
	select {
	case msg := <-f.messages:
		return msg
	case <-time.After(testDeadline):
		t.Fatal("no message reached the inbox")

		return agent.Message{}
	}
}

func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "chat")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("RemoveAll: %v", err)
		}
	})

	return filepath.Join(dir, "s.sock")
}

func startServer(t *testing.T, inbox agent.Inbox) (*Server, string) {
	t.Helper()
	path := shortSocketPath(t)
	srv := NewServer(path, inbox)
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	return srv, path
}

type testClient struct {
	conn   net.Conn
	frames chan Frame
}

func dial(t *testing.T, path string) *testClient {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c := &testClient{conn: conn, frames: make(chan Frame, 64)}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !strings.Contains(err.Error(), "closed") {
			t.Errorf("closing client: %v", err)
		}
	})
	go func() {
		defer close(c.frames)
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
		for scanner.Scan() {
			var frame Frame
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				return
			}
			c.frames <- frame
		}
	}()

	return c
}

func (c *testClient) sendRaw(t *testing.T, raw string) {
	t.Helper()
	if _, err := io.WriteString(c.conn, raw); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (c *testClient) send(t *testing.T, text string) {
	t.Helper()
	line, err := json.Marshal(Frame{Kind: KindMessage, Text: text})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	c.sendRaw(t, string(line)+"\n")
}

func (c *testClient) sendFrame(t *testing.T, frame Frame) {
	t.Helper()
	line, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	c.sendRaw(t, string(line)+"\n")
}

func (c *testClient) next(t *testing.T) Frame {
	t.Helper()
	select {
	case frame, ok := <-c.frames:
		if !ok {
			t.Fatal("connection closed before a frame arrived")
		}

		return frame
	case <-time.After(testDeadline):
		t.Fatal("no frame arrived")

		return Frame{}
	}
}

func connect(t *testing.T, path string, inbox *fakeInbox) (*testClient, string) {
	t.Helper()
	c := dial(t, path)
	c.send(t, "hello")
	msg := inbox.receive(t)

	return c, msg.Origin.Session
}

func TestServer_MessageReachesInboxWithSSHOrigin(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)

	dial(t, path).send(t, "turn on the lights")

	msg := inbox.receive(t)
	if msg.Origin.Channel != agent.ChannelSSH {
		t.Errorf("channel = %q, want %q", msg.Origin.Channel, agent.ChannelSSH)
	}
	if !strings.HasPrefix(msg.Origin.Session, "ssh-") {
		t.Errorf("session = %q, want ssh-<n>", msg.Origin.Session)
	}
	if msg.Text != "turn on the lights" {
		t.Errorf("text = %q", msg.Text)
	}
	if msg.ID == "" {
		t.Error("message has no ID")
	}
}

func TestServer_ReplyGoesOnlyToAskingSession(t *testing.T) {
	inbox := newFakeInbox()
	srv, path := startServer(t, inbox)

	clientA, sessionA := connect(t, path, inbox)
	clientB, _ := connect(t, path, inbox)

	err := srv.Deliver(context.Background(), agent.Reply{
		Origin: agent.Origin{Channel: agent.ChannelSSH, Session: sessionA},
		Text:   "for A",
	})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if got := clientA.next(t); got.Kind != KindReply || got.Text != "for A" {
		t.Errorf("A got %+v", got)
	}

	srv.Observe(agent.Exchange{})
	if got := clientB.next(t); got.Kind != KindVoice {
		t.Errorf("B got %+v, want the voice frame", got)
	}
}

func TestServer_VoiceExchangeIsMirroredToAllSessions(t *testing.T) {
	inbox := newFakeInbox()
	srv, path := startServer(t, inbox)

	clients := make([]*testClient, 0, 2)
	for range 2 {
		c, _ := connect(t, path, inbox)
		clients = append(clients, c)
	}

	srv.Observe(agent.Exchange{
		Message: agent.Message{Text: "what time is it"},
		Reply:   agent.Reply{Text: "noon"},
	})

	for i, c := range clients {
		got := c.next(t)
		want := Frame{Kind: KindVoice, User: "what time is it", Text: "noon"}
		if got != want {
			t.Errorf("client %d got %+v, want %+v", i, got, want)
		}
	}
}

func TestServer_SocketMode0600(t *testing.T) {
	_, path := startServer(t, newFakeInbox())

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

func TestServer_IgnoresBlankLines(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)

	c := dial(t, path)
	c.sendRaw(t, "\n   \n")
	c.send(t, "   ")
	c.send(t, "real")

	if msg := inbox.receive(t); msg.Text != "real" {
		t.Errorf("first message = %q, want %q", msg.Text, "real")
	}
}

func TestServer_AcceptsLongLine(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)

	long := strings.Repeat("x", 100*1024)
	dial(t, path).send(t, long)

	if msg := inbox.receive(t); msg.Text != long {
		t.Errorf("long line mangled: got %d bytes, want %d", len(msg.Text), len(long))
	}
}

func TestRunClient_PrintsErrorForOversizedLine(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)

	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	runDone := make(chan error, 1)
	go func() {
		err := RunClient(ctx, path, inRead, outWrite, false)
		if closeErr := outWrite.Close(); closeErr != nil {
			t.Errorf("closing output: %v", closeErr)
		}
		runDone <- err
	}()

	// JSON escapes '<' as \u003c, so this line fits the client's scanner but its frame does not
	// fit the server's.
	oversized := strings.Repeat("<", maxLineBytes/4) + "\n"
	go func() {
		if _, err := io.WriteString(inWrite, oversized); err != nil {
			t.Errorf("writing input: %v", err)
		}
	}()

	output, err := io.ReadAll(outRead)
	if err != nil {
		t.Fatalf("reading output: %v", err)
	}
	if !strings.Contains(string(output), "error: message too long") {
		t.Errorf("output = %q, want the daemon's message-too-long error", output)
	}

	select {
	case err := <-runDone:
		if err == nil {
			t.Error("RunClient returned nil, want an error for the closed connection")
		}
	case <-time.After(testDeadline):
		t.Fatal("RunClient did not return after the daemon closed the connection")
	}

	if err := inWrite.Close(); err != nil {
		t.Errorf("closing input: %v", err)
	}
}

func TestServer_InboxFullSendsErrorFrame(t *testing.T) {
	inbox := newFakeInbox()
	inbox.err = agent.ErrInboxFull
	_, path := startServer(t, inbox)

	c := dial(t, path)
	c.send(t, "hi")

	got := c.next(t)
	if got.Kind != KindError || !strings.Contains(got.Text, "inbox full") {
		t.Errorf("got %+v, want an error frame about the full inbox", got)
	}
}

func TestServer_DeliverToDisconnectedSessionReturnsError(t *testing.T) {
	inbox := newFakeInbox()
	srv, path := startServer(t, inbox)
	reply := func(session string) agent.Reply {
		return agent.Reply{Origin: agent.Origin{Channel: agent.ChannelSSH, Session: session}, Text: "x"}
	}

	if err := srv.Deliver(context.Background(), reply("ssh-999")); err == nil {
		t.Error("Deliver to an unknown session returned nil")
	}

	c, session := connect(t, path, inbox)
	if err := c.conn.Close(); err != nil {
		t.Fatalf("closing client: %v", err)
	}

	deadline := time.After(testDeadline)
	for srv.Deliver(context.Background(), reply(session)) == nil {
		select {
		case <-deadline:
			t.Fatal("Deliver still succeeds after the client disconnected")
		default:
			runtime.Gosched()
		}
	}
}

func TestServer_SlowClientDoesNotBlockObserve(t *testing.T) {
	inbox := newFakeInbox()
	srv, path := startServer(t, inbox)

	connect(t, path, inbox)

	exchange := agent.Exchange{
		Message: agent.Message{Text: "q"},
		Reply:   agent.Reply{Text: strings.Repeat("y", 64*1024)},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			srv.Observe(exchange)
		}
	}()

	select {
	case <-done:
	case <-time.After(testDeadline):
		t.Fatal("Observe blocked on a client that never reads")
	}
}

func TestServer_RemovesStaleSocket(t *testing.T) {
	path := shortSocketPath(t)

	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatalf("closing stale listener: %v", err)
	}

	srv := NewServer(path, newFakeInbox())
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start over a stale socket: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestServer_RefusesLiveSocket(t *testing.T) {
	_, path := startServer(t, newFakeInbox())

	second := NewServer(path, newFakeInbox())
	if err := second.Start(context.Background()); err == nil {
		t.Error("Start over a live socket returned nil")
		if err := second.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}

	dial(t, path)
}

func TestServer_RefusesNonSocketFile(t *testing.T) {
	path := shortSocketPath(t)
	if err := os.WriteFile(path, []byte("precious"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := NewServer(path, newFakeInbox()).Start(context.Background()); err == nil {
		t.Error("Start over a regular file returned nil")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the regular file was removed: %v", err)
	}
}

func TestRunClient_PrintsReplyAndVoiceLines(t *testing.T) {
	inbox := newFakeInbox()
	srv, path := startServer(t, inbox)

	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	runDone := make(chan error, 1)
	go func() {
		err := RunClient(ctx, path, inRead, outWrite, false)
		if closeErr := outWrite.Close(); closeErr != nil {
			t.Errorf("closing output: %v", closeErr)
		}
		runDone <- err
	}()

	if _, err := io.WriteString(inWrite, "\nhello\n"); err != nil {
		t.Fatalf("writing input: %v", err)
	}
	msg := inbox.receive(t)
	if msg.Text != "hello" {
		t.Fatalf("inbox got %q, want hello", msg.Text)
	}

	err := srv.Deliver(ctx, agent.Reply{Origin: msg.Origin, Text: "hi there"})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	srv.Observe(agent.Exchange{
		Message: agent.Message{Text: "lights"},
		Reply:   agent.Reply{Text: "done"},
	})

	reader := bufio.NewReader(outRead)
	want := []string{"agent> hi there", "[voice] you: lights", "[voice] agent: done"}
	for _, line := range want {
		got, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading output: %v", err)
		}
		if strings.TrimSuffix(got, "\n") != line {
			t.Errorf("output line = %q, want %q", got, line)
		}
	}

	if err := inWrite.Close(); err != nil {
		t.Fatalf("closing input: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Errorf("RunClient: %v", err)
		}
	case <-time.After(testDeadline):
		t.Fatal("RunClient did not return after input EOF")
	}
}

type speakFixture struct {
	in  io.Writer
	out chan string
}

func runClientFixture(t *testing.T, path string, speak bool) speakFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	runDone := make(chan error, 1)
	go func() {
		err := RunClient(ctx, path, inRead, outWrite, speak)
		if closeErr := outWrite.Close(); closeErr != nil {
			t.Errorf("closing output: %v", closeErr)
		}
		runDone <- err
	}()

	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(outRead)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()

	t.Cleanup(func() {
		if err := inWrite.Close(); err != nil {
			t.Errorf("closing input: %v", err)
		}
		select {
		case err := <-runDone:
			if err != nil {
				t.Errorf("RunClient: %v", err)
			}
		case <-time.After(testDeadline):
			t.Error("RunClient did not return after input EOF")
		}
		cancel()
	})

	return speakFixture{in: inWrite, out: lines}
}

func (f speakFixture) write(t *testing.T, text string) {
	t.Helper()
	if _, err := io.WriteString(f.in, text); err != nil {
		t.Fatalf("writing input: %v", err)
	}
}

func (f speakFixture) line(t *testing.T) string {
	t.Helper()
	select {
	case line, ok := <-f.out:
		if !ok {
			t.Fatal("output closed before a line arrived")
		}

		return line
	case <-time.After(testDeadline):
		t.Fatal("no output line arrived")

		return ""
	}
}

func TestRunClient_SpeakCommandIsNotSentAsMessage(t *testing.T) {
	for _, command := range []string{"/speak on", "  /SPEAK   On  ", "/SPEAK   On"} {
		t.Run(strings.TrimSpace(command), func(t *testing.T) {
			inbox := newFakeInbox()
			_, path := startServer(t, inbox)
			client := runClientFixture(t, path, false)

			client.write(t, command+"\nhello\n")

			if got := client.line(t); got != "* speak: on" {
				t.Errorf("output = %q, want the notice", got)
			}
			msg := inbox.receive(t)
			if msg.Text != "hello" {
				t.Errorf("first message = %q, want hello (the command must not be a message)", msg.Text)
			}
			if !msg.Speak {
				t.Error("message after /speak on should have Speak set")
			}
		})
	}
}

func TestRunClient_InitialSpeakSentFirst(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := runClientFixture(t, path, true)

	client.write(t, "hello\n")

	if got := client.line(t); got != "* speak: on" {
		t.Errorf("output = %q, want the notice", got)
	}
	if msg := inbox.receive(t); !msg.Speak {
		t.Error("first message should carry Speak after an initial speak on")
	}
}

func TestRunClient_UnknownSlashLineIsAMessage(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := runClientFixture(t, path, false)

	client.write(t, "/help\n/speakers on\n")

	for _, want := range []string{"/help", "/speakers on"} {
		if msg := inbox.receive(t); msg.Text != want {
			t.Errorf("message = %q, want %q", msg.Text, want)
		}
	}
}

func TestRunClient_SpeakWithoutArgumentPrintsUsage(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := runClientFixture(t, path, false)

	client.write(t, "/speak\n/speak maybe\nhello\n")

	for range 2 {
		if got := client.line(t); got != "usage: /speak on|off" {
			t.Errorf("output = %q, want the usage line", got)
		}
	}
	msg := inbox.receive(t)
	if msg.Text != "hello" || msg.Speak {
		t.Errorf("first message = %+v, want plain hello without Speak", msg)
	}
}

func TestRunClient_SpeakWithExtraWordsIsAMessage(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := runClientFixture(t, path, false)

	client.write(t, "/speak on please turn the light on\n/speak on off\n")

	for _, want := range []string{"/speak on please turn the light on", "/speak on off"} {
		msg := inbox.receive(t)
		if msg.Text != want || msg.Speak {
			t.Errorf("message = %+v, want %q without Speak", msg, want)
		}
	}
}

func TestServer_MessageCarriesSpeakFalseByDefault(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)

	dial(t, path).send(t, "hi")

	if msg := inbox.receive(t); msg.Speak {
		t.Error("Speak should default to false")
	}
}

func TestServer_SpeakOnSetsFlagForLaterMessages(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := dial(t, path)

	client.send(t, "before")
	client.sendFrame(t, Frame{Kind: KindSpeak, Text: "on"})
	client.send(t, "after")

	if msg := inbox.receive(t); msg.Speak {
		t.Error("message before speak on should not be spoken")
	}
	if msg := inbox.receive(t); !msg.Speak {
		t.Error("message after speak on should be spoken")
	}
}

func TestServer_SpeakOffClearsFlag(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	client := dial(t, path)

	client.sendFrame(t, Frame{Kind: KindSpeak, Text: "on"})
	client.sendFrame(t, Frame{Kind: KindSpeak, Text: "off"})
	client.send(t, "quiet")

	if msg := inbox.receive(t); msg.Speak {
		t.Error("message after speak off should not be spoken")
	}
}

func TestServer_SpeakIsPerSession(t *testing.T) {
	inbox := newFakeInbox()
	_, path := startServer(t, inbox)
	clientA, sessionA := connect(t, path, inbox)
	clientB, sessionB := connect(t, path, inbox)

	clientA.sendFrame(t, Frame{Kind: KindSpeak, Text: "on"})
	if got := clientA.next(t); got.Kind != KindNotice {
		t.Fatalf("frame = %+v, want a notice", got)
	}
	clientA.send(t, "from A")
	clientB.send(t, "from B")

	spoken := map[string]bool{}
	for range 2 {
		msg := inbox.receive(t)
		spoken[msg.Origin.Session] = msg.Speak
	}
	if !spoken[sessionA] {
		t.Error("session A opted in but its message is not spoken")
	}
	if spoken[sessionB] {
		t.Error("session B never opted in but its message is spoken")
	}
}

func TestServer_SpeakBadValueSendsError(t *testing.T) {
	for _, value := range []string{"", "maybe", "ON"} {
		t.Run("value_"+value, func(t *testing.T) {
			inbox := newFakeInbox()
			_, path := startServer(t, inbox)
			client := dial(t, path)

			client.sendFrame(t, Frame{Kind: KindSpeak, Text: value})
			got := client.next(t)
			if got.Kind != KindError || !strings.Contains(got.Text, "speak on|off") {
				t.Errorf("frame = %+v, want an error with a usage hint", got)
			}

			client.send(t, "hi")
			if msg := inbox.receive(t); msg.Speak {
				t.Error("a bad speak value must not change the flag")
			}
		})
	}
}

func TestServer_SpeakSendsNotice(t *testing.T) {
	tests := []struct{ value, want string }{
		{"on", "speak: on"},
		{"off", "speak: off"},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			inbox := newFakeInbox()
			_, path := startServer(t, inbox)
			client := dial(t, path)

			client.sendFrame(t, Frame{Kind: KindSpeak, Text: tt.value})

			got := client.next(t)
			if got.Kind != KindNotice || got.Text != tt.want {
				t.Errorf("frame = %+v, want notice %q", got, tt.want)
			}
		})
	}
}

func TestDefaultSocketPath(t *testing.T) {
	tests := []struct {
		name string
		xdg  string
		want string
	}{
		{"xdg_runtime_dir", "/run/user/1000", "/run/user/1000/ai-assistant-driver.sock"},
		{"temp_dir_fallback", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", tt.xdg)
			got := DefaultSocketPath()
			if tt.want != "" && got != tt.want {
				t.Errorf("DefaultSocketPath() = %q, want %q", got, tt.want)
			}
			if tt.want == "" && !strings.HasPrefix(filepath.Base(got), "ai-assistant-driver-") {
				t.Errorf("DefaultSocketPath() = %q, want a per-user temp file", got)
			}
		})
	}
}

func TestIsStaleSocketErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"connection_refused", &net.OpError{Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, true},
		{"no_such_file", &net.OpError{Err: os.NewSyscallError("connect", syscall.ENOENT)}, true},
		{"backlog_full", &net.OpError{Err: os.NewSyscallError("connect", syscall.EAGAIN)}, false},
		{"permission_denied", &net.OpError{Err: os.NewSyscallError("connect", syscall.EACCES)}, false},
		{"generic", errors.New("boom"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isStaleSocketErr(tt.err); got != tt.want {
				t.Errorf("isStaleSocketErr() = %v, want %v", got, tt.want)
			}
		})
	}
}
