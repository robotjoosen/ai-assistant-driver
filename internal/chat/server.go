package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
)

// outgoingQueueSize is how many frames may wait for one session's writer.
const outgoingQueueSize = 16

// Server accepts chat clients on a unix socket. It is the agent.Sink of the
// SSH channel and an agent.Observer of voice exchanges.
type Server struct {
	socketPath string
	inbox      agent.Inbox

	mu       sync.Mutex // guards listener, sessions and closed
	listener net.Listener
	sessions map[string]*session
	closed   bool

	closing   chan struct{}
	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
	nextID    atomic.Uint64
}

// NewServer returns a server that will listen on socketPath and queue typed
// messages in inbox.
func NewServer(socketPath string, inbox agent.Inbox) *Server {
	return &Server{
		socketPath: socketPath,
		inbox:      inbox,
		sessions:   make(map[string]*session),
		closing:    make(chan struct{}),
	}
}

// session is one connected client. Frames go through a bounded queue drained by
// a writer goroutine, so a client that never reads cannot block the agent.
type session struct {
	id   string
	conn net.Conn
	out  chan Frame
	done chan struct{}
	once sync.Once

	// speak is whether this session's replies are also spoken. Only the read loop
	// writes it; atomic keeps it safe regardless.
	speak atomic.Bool
}

func (s *session) close() {
	s.once.Do(func() {
		close(s.done)
		if err := s.conn.Close(); err != nil {
			slog.Debug("closing chat connection", "session", s.id, "error", err)
		}
	})
}

// enqueue queues frame without blocking; it reports false when the queue is
// full or the session is closed.
func (s *session) enqueue(frame Frame) bool {
	select {
	case <-s.done:
		return false
	default:
	}

	select {
	case s.out <- frame:
		return true
	default:
		slog.Warn("chat client too slow, dropping frame", "session", s.id, "kind", frame.Kind)
		return false
	}
}

// Start listens on the socket and serves clients until ctx is done or Close is
// called. A stale socket file is replaced; a live one is an error.
func (s *Server) Start(ctx context.Context) error {
	if err := s.removeStaleSocket(); err != nil {
		return err
	}

	listener, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", s.socketPath, err)
	}

	if err := os.Chmod(s.socketPath, 0o600); err != nil {
		if closeErr := listener.Close(); closeErr != nil {
			slog.Warn("closing listener", "error", closeErr)
		}

		return fmt.Errorf("restricting socket %s: %w", s.socketPath, err)
	}

	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()

	s.wg.Add(1)
	go s.acceptLoop(listener)

	go func() {
		select {
		case <-ctx.Done():
			if err := s.Close(); err != nil {
				slog.Warn("closing chat server", "error", err)
			}
		case <-s.closing:
		}
	}()

	slog.Info("chat socket listening", "path", s.socketPath)

	return nil
}

func (s *Server) removeStaleSocket() error {
	info, err := os.Lstat(s.socketPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking socket %s: %w", s.socketPath, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket", s.socketPath)
	}

	conn, err := net.DialTimeout("unix", s.socketPath, time.Second)
	if err == nil {
		if closeErr := conn.Close(); closeErr != nil {
			slog.Debug("closing probe connection", "error", closeErr)
		}

		return fmt.Errorf("socket %s is already in use", s.socketPath)
	}

	if !isStaleSocketErr(err) {
		return fmt.Errorf("probing socket %s: %w", s.socketPath, err)
	}

	if err := os.Remove(s.socketPath); err != nil {
		return fmt.Errorf("removing stale socket %s: %w", s.socketPath, err)
	}

	return nil
}

// isStaleSocketErr reports whether a failed dial means nobody listens on the
// socket. Other errors (a full backlog, permissions) say nothing about that, so
// the file must be left alone.
func isStaleSocketErr(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}

// Close stops listening, disconnects every client and waits for the server's
// goroutines. It is safe to call more than once.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		close(s.closing)

		s.mu.Lock()
		s.closed = true
		listener := s.listener
		sessions := make([]*session, 0, len(s.sessions))
		for _, sess := range s.sessions {
			sessions = append(sessions, sess)
		}
		s.mu.Unlock()

		if listener != nil {
			if err := listener.Close(); err != nil {
				s.closeErr = fmt.Errorf("closing listener: %w", err)
			}
		}
		for _, sess := range sessions {
			sess.close()
		}
		s.wg.Wait()
	})

	return s.closeErr
}

func (s *Server) acceptLoop(listener net.Listener) {
	defer s.wg.Done()

	for {
		conn, err := listener.Accept()
		if err != nil {
			select {
			case <-s.closing:
			default:
				slog.Error("accepting chat connection", "error", err)
			}

			return
		}

		s.wg.Add(1)
		go s.serve(conn)
	}
}

func (s *Server) serve(conn net.Conn) {
	defer s.wg.Done()

	sess := &session{
		id:   fmt.Sprintf("ssh-%d", s.nextID.Add(1)),
		conn: conn,
		out:  make(chan Frame, outgoingQueueSize),
		done: make(chan struct{}),
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		sess.close()

		return
	}
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.sessions, sess.id)
		s.mu.Unlock()
		sess.close()
	}()

	slog.Info("chat client connected", "session", sess.id)

	s.wg.Add(1)
	go s.writeLoop(sess)

	s.readLoop(sess)

	slog.Info("chat client disconnected", "session", sess.id)
}

func (s *Server) writeLoop(sess *session) {
	defer s.wg.Done()

	encoder := json.NewEncoder(sess.conn)
	for {
		select {
		case frame := <-sess.out:
			if err := encoder.Encode(frame); err != nil {
				slog.Debug("writing chat frame", "session", sess.id, "error", err)
				sess.close()

				return
			}
		case <-sess.done:
			return
		}
	}
}

func (s *Server) readLoop(sess *session) {
	scanner := bufio.NewScanner(sess.conn)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var frame Frame
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			sess.enqueue(Frame{Kind: KindError, Text: "invalid frame: " + err.Error()})

			continue
		}
		if frame.Kind == KindSpeak {
			handleSpeak(sess, frame.Text)

			continue
		}
		if frame.Kind != KindMessage {
			sess.enqueue(Frame{Kind: KindError, Text: fmt.Sprintf("unexpected frame kind %q", frame.Kind)})

			continue
		}
		if strings.TrimSpace(frame.Text) == "" {
			continue
		}

		msg := agent.Message{
			ID:     agent.NewMessageID(),
			Origin: agent.Origin{Channel: agent.ChannelSSH, Session: sess.id},
			Text:   frame.Text,
			Speak:  sess.speak.Load(),
			At:     time.Now(),
		}
		if err := s.inbox.Put(msg); err != nil {
			sess.enqueue(Frame{Kind: KindError, Text: err.Error()})
		}
	}

	if err := scanner.Err(); err != nil && !errors.Is(err, net.ErrClosed) {
		slog.Warn("reading chat client", "session", sess.id, "error", err)
	}
}

// handleSpeak applies a speak frame to sess and answers with a notice, or with
// an error frame (changing nothing) for any value but "on" or "off".
func handleSpeak(sess *session, value string) {
	switch value {
	case "on", "off":
		sess.speak.Store(value == "on")
		sess.enqueue(Frame{Kind: KindNotice, Text: "speak: " + value})
	default:
		sess.enqueue(Frame{Kind: KindError, Text: "usage: speak on|off"})
	}
}

// Deliver sends reply to the session that asked. It never blocks on the client;
// it errors when the session is gone or its queue is full.
func (s *Server) Deliver(_ context.Context, reply agent.Reply) error {
	s.mu.Lock()
	sess := s.sessions[reply.Origin.Session]
	s.mu.Unlock()

	if sess == nil {
		return fmt.Errorf("chat session %q is gone", reply.Origin.Session)
	}
	if !sess.enqueue(Frame{Kind: KindReply, Text: reply.Text}) {
		return fmt.Errorf("chat session %q cannot take the reply", reply.Origin.Session)
	}

	return nil
}

// Observe shows a voice exchange to every session. It never blocks: Observe runs
// on the agent's worker goroutine.
func (s *Server) Observe(ex agent.Exchange) {
	s.mu.Lock()
	sessions := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	frame := Frame{Kind: KindVoice, User: ex.Message.Text, Text: ex.Reply.Text}
	for _, sess := range sessions {
		sess.enqueue(frame)
	}
}
