package tts

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEncodeWAV_GoldenBytes(t *testing.T) {
	pcm := []byte{0x01, 0x02, 0x03, 0x04}

	want := []byte{
		'R', 'I', 'F', 'F', 40, 0, 0, 0, 'W', 'A', 'V', 'E',
		'f', 'm', 't', ' ', 16, 0, 0, 0,
		1, 0, // PCM
		1, 0, // mono
		0x80, 0x3e, 0, 0, // 16000 Hz
		0x00, 0x7d, 0, 0, // 32000 bytes per second
		2, 0, // block align
		16, 0, // bits per sample
		'd', 'a', 't', 'a', 4, 0, 0, 0,
		0x01, 0x02, 0x03, 0x04,
	}

	got, err := EncodeWAV(pcm, 16000, 16, 1)
	if err != nil {
		t.Fatalf("EncodeWAV() error = %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("EncodeWAV() =\n% x\nwant\n% x", got, want)
	}
}

func TestEncodeWAV_ConvertsToOutputFormat(t *testing.T) {
	tests := []struct {
		name                        string
		pcm                         []byte
		sampleRate, bitDepth, chans int
		wantDataSize                int
		wantFirstSample, wantSecond int16
	}{
		{"passthrough_16k_mono", samples16(1000, 3200), 16000, 16, 1, 6400, 1000, 1001},
		{"resample_22050_one_second", samples16(0, 22050), 22050, 16, 1, 32000, 0, 1},
		{"stereo_keeps_left", samples16(10, 4), 16000, 16, 2, 4, 10, 12},
		{"32bit_keeps_high_half", samples32(7, 3), 16000, 32, 1, 6, 7, 8},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EncodeWAV(tt.pcm, tt.sampleRate, tt.bitDepth, tt.chans)
			if err != nil {
				t.Fatalf("EncodeWAV() error = %v", err)
			}

			if len(got) != 44+tt.wantDataSize {
				t.Fatalf("len = %d, want %d", len(got), 44+tt.wantDataSize)
			}

			header := map[string]uint32{
				"riff size":   binary.LittleEndian.Uint32(got[4:8]),
				"sample rate": binary.LittleEndian.Uint32(got[24:28]),
				"byte rate":   binary.LittleEndian.Uint32(got[28:32]),
				"data size":   binary.LittleEndian.Uint32(got[40:44]),
				"channels":    uint32(binary.LittleEndian.Uint16(got[22:24])),
				"bits":        uint32(binary.LittleEndian.Uint16(got[34:36])),
			}
			want := map[string]uint32{
				"riff size":   uint32(36 + tt.wantDataSize),
				"sample rate": OutputSampleRate,
				"byte rate":   OutputSampleRate * OutputChannels * OutputBitDepth / 8,
				"data size":   uint32(tt.wantDataSize),
				"channels":    OutputChannels,
				"bits":        OutputBitDepth,
			}
			for field, value := range want {
				if header[field] != value {
					t.Errorf("%s = %d, want %d", field, header[field], value)
				}
			}

			first := int16(binary.LittleEndian.Uint16(got[44:]))
			second := int16(binary.LittleEndian.Uint16(got[46:]))
			if first != tt.wantFirstSample || second != tt.wantSecond {
				t.Errorf("first samples = %d, %d, want %d, %d",
					first, second, tt.wantFirstSample, tt.wantSecond)
			}
		})
	}
}

func TestEncodeWAV_RejectsEmptyPCM(t *testing.T) {
	if _, err := EncodeWAV(nil, 16000, 16, 1); err == nil {
		t.Error("EncodeWAV(nil) error = nil, want an error")
	}
}

// samples16 returns count 16-bit samples counting up from start.
func samples16(start, count int) []byte {
	out := make([]byte, 0, count*2)
	for i := range count {
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(start+i)))
	}

	return out
}

// samples32 returns count 32-bit samples whose high 16 bits count up from start.
func samples32(start, count int) []byte {
	out := make([]byte, 0, count*4)
	for i := range count {
		out = binary.LittleEndian.AppendUint32(out, uint32(start+i)<<16|0xffff)
	}

	return out
}
