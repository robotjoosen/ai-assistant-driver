package tts

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// silentPiper accepts one connection, reads what the client sends and never answers.
func silentPiper(t *testing.T) (host string, port int) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Logf("closing listener: %v", err)
		}
	})

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		if _, err := io.Copy(io.Discard, conn); err != nil {
			t.Logf("fake Piper read: %v", err)
		}
	}()

	addr := listener.Addr().(*net.TCPAddr)

	return addr.IP.String(), addr.Port
}

func TestWyomingSynthesizer_ReturnsWhenContextIsCancelled(t *testing.T) {
	host, port := silentPiper(t)
	synthesizer := &WyomingSynthesizer{host: host, port: port, language: "en"}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	done := make(chan error, 1)
	go func() {
		_, err := synthesizer.Synthesize(ctx, "hello")
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Synthesize() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Synthesize() kept waiting for Piper after the context was cancelled")
	}
}
