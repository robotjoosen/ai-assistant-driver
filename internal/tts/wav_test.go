package tts

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEncodeWAV_GoldenBytes(t *testing.T) {
	pcm := []byte{0x01, 0x02, 0x03, 0x04}

	// Piper's own format: 22050 Hz, 16-bit mono, written as synthesized.
	want := []byte{
		'R', 'I', 'F', 'F', 40, 0, 0, 0, 'W', 'A', 'V', 'E',
		'f', 'm', 't', ' ', 16, 0, 0, 0,
		1, 0, // PCM
		1, 0, // mono
		0x22, 0x56, 0, 0, // 22050 Hz
		0x44, 0xac, 0, 0, // 44100 bytes per second
		2, 0, // block align
		16, 0, // bits per sample
		'd', 'a', 't', 'a', 4, 0, 0, 0,
		0x01, 0x02, 0x03, 0x04,
	}

	got, err := EncodeWAV(pcm, 22050, 16, 1)
	if err != nil {
		t.Fatalf("EncodeWAV() error = %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("EncodeWAV() =\n% x\nwant\n% x", got, want)
	}
}

func TestEncodeWAV_KeepsTheSynthesizerFormat(t *testing.T) {
	tests := []struct {
		name                           string
		sampleRate, bitDepth, channels int
	}{
		{"mono_16000", 16000, 16, 1},
		{"stereo_48000", 48000, 16, 2},
		{"32bit_mono_16000", 16000, 32, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pcm := make([]byte, 4416)
			for i := range pcm {
				pcm[i] = byte(i)
			}

			wav, err := EncodeWAV(pcm, tt.sampleRate, tt.bitDepth, tt.channels)
			if err != nil {
				t.Fatalf("EncodeWAV() error = %v", err)
			}

			blockAlign := tt.channels * tt.bitDepth / 8
			want := []byte("RIFF")
			want = binary.LittleEndian.AppendUint32(want, uint32(36+len(pcm)))
			want = append(want, "WAVEfmt "...)
			want = binary.LittleEndian.AppendUint32(want, 16)
			want = binary.LittleEndian.AppendUint16(want, 1)
			want = binary.LittleEndian.AppendUint16(want, uint16(tt.channels))
			want = binary.LittleEndian.AppendUint32(want, uint32(tt.sampleRate))
			want = binary.LittleEndian.AppendUint32(want, uint32(tt.sampleRate*blockAlign))
			want = binary.LittleEndian.AppendUint16(want, uint16(blockAlign))
			want = binary.LittleEndian.AppendUint16(want, uint16(tt.bitDepth))
			want = append(want, "data"...)
			want = binary.LittleEndian.AppendUint32(want, uint32(len(pcm)))
			want = append(want, pcm...)

			if !bytes.Equal(wav, want) {
				t.Errorf("EncodeWAV() header = % x, want % x (PCM unchanged)", wav[:44], want[:44])
			}
		})
	}
}

func TestEncodeWAV_RejectsEmptyPCM(t *testing.T) {
	if _, err := EncodeWAV(nil, 22050, 16, 1); err == nil {
		t.Error("EncodeWAV(nil) error = nil, want an error")
	}
}
