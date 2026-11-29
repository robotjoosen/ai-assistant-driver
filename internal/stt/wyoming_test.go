package stt

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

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
