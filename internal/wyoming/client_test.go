package wyoming

import (
	"bytes"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestClient_WriteEventReadEventRoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		event   *Event
		payload []byte
	}{
		{"data_and_payload", NewAudioChunkEvent(16000, 2, 1, 5, 4), []byte{1, 2, 3, 4}},
		{"data_only", NewTranscribeEvent("en"), nil},
		{"payload_only", &Event{Type: EventAudioChunk}, []byte("pcm")},
		{"newline_in_data", NewSynthesizeEvent("one\ntwo"), nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writerConn, readerConn := net.Pipe()
			defer writerConn.Close()
			defer readerConn.Close()

			writer := &Client{conn: writerConn}
			reader := &Client{conn: readerConn}

			// A second event right behind the first proves the reader takes exactly the
			// announced data and payload bytes and no more.
			follow := NewAudioStopEvent(9)
			written := make(chan error, 1)
			go func() {
				if err := writer.WriteEvent(tt.event, tt.payload); err != nil {
					written <- err
					return
				}
				written <- writer.WriteEvent(follow, nil)
			}()

			got, payload := readEvent(t, reader)
			assertEvent(t, got, tt.event)
			if !bytes.Equal(payload, tt.payload) {
				t.Errorf("payload = %v, want %v", payload, tt.payload)
			}

			gotFollow, followPayload := readEvent(t, reader)
			assertEvent(t, gotFollow, follow)
			if len(followPayload) != 0 {
				t.Errorf("follow-up payload = %v, want none", followPayload)
			}

			if err := <-written; err != nil {
				t.Fatalf("WriteEvent() error = %v", err)
			}
		})
	}
}

func readEvent(t *testing.T, reader *Client) (*Event, []byte) {
	t.Helper()

	event, payload, err := reader.ReadEventWithTimeout(5 * time.Second)
	if err != nil {
		t.Fatalf("ReadEvent() error = %v", err)
	}

	return event, payload
}

func assertEvent(t *testing.T, got, want *Event) {
	t.Helper()

	if got.Type != want.Type {
		t.Errorf("type = %q, want %q", got.Type, want.Type)
	}

	// JSON numbers come back as float64, so compare the encoded data.
	gotData, err := json.Marshal(got.Data)
	if err != nil {
		t.Fatalf("marshal got data: %v", err)
	}
	wantData, err := json.Marshal(want.Data)
	if err != nil {
		t.Fatalf("marshal want data: %v", err)
	}
	if !bytes.Equal(gotData, wantData) {
		t.Errorf("data = %s, want %s", gotData, wantData)
	}
}
