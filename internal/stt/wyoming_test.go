package stt

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/config"
	"github.com/robotjoosen/ai-assistant-driver/internal/vad"
)

// eventTypes reads Wyoming events from conn until it has want of them and returns their types.
func eventTypes(t *testing.T, conn net.Conn, want int) []string {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	reader := bufio.NewReader(conn)
	var types []string
	for len(types) < want {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("reading event header after %v: %v", types, err)
		}

		var header struct {
			Type          string `json:"type"`
			DataLength    int    `json:"data_length"`
			PayloadLength int    `json:"payload_length"`
		}
		if err := json.Unmarshal(line, &header); err != nil {
			t.Fatalf("event header %q: %v", line, err)
		}
		if _, err := io.CopyN(io.Discard, reader, int64(header.DataLength+header.PayloadLength)); err != nil {
			t.Fatalf("reading event body: %v", err)
		}

		types = append(types, header.Type)
	}

	return types
}

func closeConn(t *testing.T, conn net.Conn) {
	t.Helper()

	if err := conn.Close(); err != nil {
		t.Logf("closing test connection: %v", err)
	}
}

func TestSTTTranscriber_ReconnectAfterWriteErrorStartsANewStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Logf("closing listener: %v", err)
		}
	})

	conns := make(chan net.Conn, 2)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conns <- conn
		}
	}()

	transcriber := &STTTranscriber{
		host:        "127.0.0.1",
		port:        listener.Addr().(*net.TCPAddr).Port,
		language:    "en",
		vadDetector: vad.NewDetector(),
	}
	chunk := make([]byte, 64)

	if err := transcriber.SendAudio(chunk); err != nil {
		t.Fatalf("first SendAudio: %v", err)
	}
	first := <-conns
	t.Cleanup(func() { closeConn(t, first) })
	if got := eventTypes(t, first, 3); got[0] != "transcribe" || got[1] != "audio-start" {
		t.Fatalf("first stream starts with %v, want transcribe, audio-start", got)
	}

	failed := transcriber.client
	if err := failed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := transcriber.SendAudio(chunk); err == nil {
		t.Fatal("SendAudio on a closed connection succeeded")
	}

	if err := transcriber.SendAudio(chunk); err != nil {
		t.Fatalf("SendAudio after reconnect: %v", err)
	}
	second := <-conns
	t.Cleanup(func() { closeConn(t, second) })
	t.Cleanup(func() {
		if err := transcriber.Close(); err != nil {
			t.Logf("closing transcriber: %v", err)
		}
	})

	got := eventTypes(t, second, 3)
	want := []string{"transcribe", "audio-start", "audio-chunk"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("reconnected stream = %v, want %v", got, want)
		}
	}
}

// fakeSTT accepts one connection and sends the given events, each a type and its JSON data.
func fakeSTT(t *testing.T, events [][2]string) (host string, port int) {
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

		for _, event := range events {
			eventType, data := event[0], event[1]
			header := fmt.Sprintf(`{"type":%q,"data_length":%d,"payload_length":0}`+"\n", eventType, len(data))
			if _, err := conn.Write([]byte(header + data)); err != nil {
				return
			}
		}

		// Hold the connection open until the client closes it.
		if _, err := conn.Read(make([]byte, 1)); err != nil {
			return
		}
	}()

	addr := listener.Addr().(*net.TCPAddr)

	return addr.IP.String(), addr.Port
}

func TestSTTTranscriber_RecvSkipsEventsBeforeTheTranscript(t *testing.T) {
	host, port := fakeSTT(t, [][2]string{
		{"transcript-start", `{}`},
		{"transcript-chunk", `{"text":"turn on"}`},
		{"transcript", `{"text":"turn on the light"}`},
	})

	transcriber, err := NewTranscriber(config.ConversationalConfig{Host: host, Port: port}, config.VadConfig{})
	if err != nil {
		t.Fatalf("NewTranscriber() error = %v", err)
	}
	t.Cleanup(func() {
		if err := transcriber.Close(); err != nil {
			t.Logf("closing transcriber: %v", err)
		}
	})

	transcript, err := transcriber.Recv()
	if err != nil {
		t.Fatalf("Recv() error = %v", err)
	}

	if transcript == nil || transcript.Text != "turn on the light" {
		t.Errorf("Recv() = %+v, want the transcript event's text", transcript)
	}
}

func TestSTTTranscriber_RecvReturnsAnErrorEvent(t *testing.T) {
	// The fake keeps the connection open, so only the error event can end the wait early.
	host, port := fakeSTT(t, [][2]string{
		{"error", `{"text":"model failed","code":"engine"}`},
	})

	transcriber, err := NewTranscriber(config.ConversationalConfig{Host: host, Port: port}, config.VadConfig{})
	if err != nil {
		t.Fatalf("NewTranscriber() error = %v", err)
	}
	t.Cleanup(func() {
		if err := transcriber.Close(); err != nil {
			t.Logf("closing transcriber: %v", err)
		}
	})

	done := make(chan error, 1)
	go func() {
		_, err := transcriber.Recv()
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "model failed") {
			t.Errorf("Recv() error = %v, want the server's error text", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Recv() kept waiting after the server sent an error event")
	}
}
