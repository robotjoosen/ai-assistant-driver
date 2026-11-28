package controller

import (
	"sync"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

func TestController_StatusIsReadableWhileRunning(t *testing.T) {
	events := make(chan esphome.VoiceAssistantEvent)
	commands := make(chan esphome.Command, 1024)
	c := New(Config{
		STT:            &fakeTranscriber{text: "hello", silence: true},
		TTSSynthesizer: fakeSynthesizer{audio: testAudio},
		WAVServer:      &fakeWAVServer{url: "http://x/a.wav"},
		Inbox:          &fakeInbox{},
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, events, nil, nil, commands, nil)

	stop := runController(c)
	defer stop()

	done := make(chan struct{})

	var readers sync.WaitGroup

	readers.Add(1)

	go func() {
		defer readers.Done()

		for {
			select {
			case <-done:
				return
			default:
				c.CurrentPhase()
				c.CurrentTranscript()
				c.CurrentLLMResponse()
			}
		}
	}()

	for range 200 {
		events <- esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseListening}
		events <- esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseIdle}
	}

	close(done)
	readers.Wait()
}
