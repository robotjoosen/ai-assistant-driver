package controller

import (
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

func TestController_ReplyServesWAVAndSendsTTSEnd(t *testing.T) {
	commands := make(chan esphome.Command, 8)
	c := New(Config{
		TTSSynthesizer: fakeSynthesizer{audio: tts.Audio{PCM: make([]byte, 64), SampleRate: 22050, BitDepth: 16, Channels: 1}},
		WAVServer:      &fakeWAVServer{url: "http://x/a.wav"},
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, nil, nil, nil, commands, nil)
	c.phase = PhaseThinking
	c.llmResponse = "hello"

	c.handleReplyStart()

	close(commands)

	var audioURL string
	for cmd := range commands {
		if cmd.Type != esphome.CommandTTSEnd {
			continue
		}
		payload, ok := cmd.Payload.(esphome.TTSEndPayload)
		if !ok {
			t.Fatalf("TTSEnd payload type = %T, want TTSEndPayload", cmd.Payload)
		}
		audioURL = payload.AudioURL
	}

	if audioURL != "http://x/a.wav" {
		t.Errorf("TTSEnd AudioURL = %q, want %q", audioURL, "http://x/a.wav")
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
}
