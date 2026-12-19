package esphome

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/mycontroller-org/esphome_api/pkg/api"
	"google.golang.org/protobuf/proto"
)

func frame(preamble byte, length, typeID uint64, body []byte) []byte {
	out := []byte{preamble}
	out = binary.AppendUvarint(out, length)
	out = binary.AppendUvarint(out, typeID)

	return append(out, body...)
}

func TestReadRawMessage_ValidatesFrameHeader(t *testing.T) {
	body, err := proto.Marshal(&api.PingRequest{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	tests := []struct {
		name    string
		input   []byte
		wantErr error
		wantMsg bool
	}{
		{"valid_ping", frame(0x00, uint64(len(body)), msgPingRequest, body), nil, true},
		{"encrypted_preamble", frame(0x01, 0, msgPingRequest, nil), errInvalidPreamble, false},
		{"garbage_preamble", frame(0x7f, 0, msgPingRequest, nil), errInvalidPreamble, false},
		{"length_near_max_uint64", frame(0x00, 1<<63, msgPingRequest, nil), errFrameTooLarge, false},
		{"length_few_gigabytes", frame(0x00, 3<<30, msgPingRequest, nil), errFrameTooLarge, false},
		{"length_just_over_limit", frame(0x00, maxFrameLength+1, msgPingRequest, nil), errFrameTooLarge, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewESPHomeClient("")
			msg, err := client.readRawMessage(bufio.NewReader(bytes.NewReader(tt.input)))

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("readRawMessage() error = %v, want %v", err, tt.wantErr)
			}

			if (msg != nil) != tt.wantMsg {
				t.Errorf("readRawMessage() message = %v, want message %v", msg, tt.wantMsg)
			}
		})
	}
}
