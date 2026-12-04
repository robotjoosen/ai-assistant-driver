package tts

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
)

// EncodeWAV wraps PCM in a WAV header for the format it was synthesized in. The device's
// announcement pipeline resamples to its own output rate, so the audio is not converted here.
func EncodeWAV(pcmData []byte, sampleRate, bitDepth, channels int) ([]byte, error) {
	if len(pcmData) == 0 {
		return nil, fmt.Errorf("no PCM data provided")
	}

	slog.Debug("WAV encoding", "pcm_size", len(pcmData),
		"sample_rate", sampleRate, "bit_depth", bitDepth, "channels", channels)

	var wavData bytes.Buffer
	wavData.Write(createWAVHeader(len(pcmData), sampleRate, bitDepth, channels))
	wavData.Write(pcmData)

	return wavData.Bytes(), nil
}

func createWAVHeader(dataSize int, sampleRate, bitsPerSample, channels int) []byte {
	buf := make([]byte, 44)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")

	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*channels*bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(channels*bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(bitsPerSample))

	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))

	return buf
}

func SaveWAVFile(pcmData []byte, sampleRate, bitDepth, channels int, directory string) (string, error) {
	wavData, err := EncodeWAV(pcmData, sampleRate, bitDepth, channels)
	if err != nil {
		return "", fmt.Errorf("failed to encode WAV: %w", err)
	}

	if err := os.MkdirAll(directory, 0755); err != nil {
		return "", fmt.Errorf("failed to create tts directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(directory, "tts-*.wav")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	defer func() {
		// Closed explicitly below on success; this covers the early returns.
		if err := tmpFile.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			slog.Debug("closing WAV temp file", "error", err)
		}
	}()

	if _, err := tmpFile.Write(wavData); err != nil {
		removeTemp(tmpFile.Name())
		return "", fmt.Errorf("failed to write WAV file: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		removeTemp(tmpFile.Name())
		return "", fmt.Errorf("failed to close temp file: %w", err)
	}

	return tmpFile.Name(), nil
}

func removeTemp(name string) {
	if err := os.Remove(name); err != nil {
		slog.Warn("removing unfinished WAV file", "path", name, "error", err)
	}
}
