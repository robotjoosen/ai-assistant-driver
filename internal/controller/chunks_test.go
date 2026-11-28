package controller

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

const longReply = "The weather in Amsterdam today is mostly sunny with a light breeze from the west. " +
	"Tomorrow it will be cloudy with some rain expected in the afternoon."

// syncWAVServer is a WAVServer safe to call from the chunk goroutine. It numbers its URLs
// and counts cleanups.
type syncWAVServer struct {
	mu       sync.Mutex
	served   int
	cleanups atomic.Int32
}

func (s *syncWAVServer) ServeWAV(string) (string, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.served++

	return fmt.Sprintf("http://x/%d.wav", s.served), func() { s.cleanups.Add(1) }, nil
}

// chunkedController returns a controller that has just spoken the first sentence of
// longReply, so the second is being synthesized in the background.
func chunkedController(t *testing.T, reply string) (*Controller, chan esphome.Command, *syncWAVServer) {
	t.Helper()

	commands := make(chan esphome.Command, 32)
	server := &syncWAVServer{}
	c := New(Config{
		ChunkedTTS:      true,
		PlaybackTimeout: time.Minute,
		TTSSynthesizer:  fakeSynthesizer{audio: testAudio},
		WAVServer:       server,
		Conversational:  ConversationalConfig{StoragePath: t.TempDir()},
	}, nil, nil, nil, commands, func() uint32 { return testMediaPlayerKey })
	c.phase = PhaseThinking
	c.llmResponse = reply

	c.handleReplyStart()
	t.Cleanup(c.endChunks)

	return c, commands, server
}

// takeCommands returns what is queued now without closing the channel, so a test can
// take commands more than once.
func takeCommands(commands chan esphome.Command) []esphome.Command {
	var taken []esphome.Command

	for {
		select {
		case cmd := <-commands:
			taken = append(taken, cmd)
		default:
			return taken
		}
	}
}

func nextChunk(t *testing.T, c *Controller) chunkResult {
	t.Helper()

	select {
	case res := <-c.chunkResults:
		return res
	case <-time.After(2 * time.Second):
		t.Fatal("no chunk was synthesized")

		return chunkResult{}
	}
}

func playMediaCommands(commands []esphome.Command) []esphome.PlayMediaPayload {
	var payloads []esphome.PlayMediaPayload

	for _, cmd := range commands {
		if payload, ok := cmd.Payload.(esphome.PlayMediaPayload); ok && cmd.Type == esphome.CommandPlayMedia {
			payloads = append(payloads, payload)
		}
	}

	return payloads
}

func TestController_ChunkedReplySpeaksFirstSentenceThenEnqueuesTheRest(t *testing.T) {
	c, commands, server := chunkedController(t, longReply)

	var firstURL string
	for _, cmd := range takeCommands(commands) {
		if payload, ok := cmd.Payload.(esphome.TTSEndPayload); ok && cmd.Type == esphome.CommandTTSEnd {
			firstURL = payload.AudioURL

			if payload.Text != longReply {
				t.Errorf("TTSEnd text = %q, want the whole reply", payload.Text)
			}
		}
	}

	if firstURL == "" {
		t.Fatal("the first sentence was not handed over with the TTS-end command")
	}

	if !c.chunking() {
		t.Fatal("expected the rest of the reply to be pending")
	}

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleChunk(nextChunk(t, c))

	queued := playMediaCommands(takeCommands(commands))
	if len(queued) != 1 || !queued[0].Enqueue || queued[0].URL == firstURL || queued[0].Key != testMediaPlayerKey {
		t.Fatalf("expected one enqueued play of the second sentence, got %+v", queued)
	}

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if got := server.cleanups.Load(); got != 2 {
		t.Errorf("cleanup ran %d times, want 2", got)
	}

	if !hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the session did not end after the last sentence")
	}

	if c.chunking() || c.ttsCleanup != nil {
		t.Error("chunk state was not cleared")
	}
}

func TestController_IdleBeforeNextChunkKeepsSessionOpen(t *testing.T) {
	c, commands, server := chunkedController(t, longReply)
	takeCommands(commands)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) || server.cleanups.Load() != 0 {
		t.Fatal("the session ended while the rest of the reply was still coming")
	}

	c.handleChunk(nextChunk(t, c))

	queued := playMediaCommands(takeCommands(commands))
	if len(queued) != 1 || queued[0].Enqueue {
		t.Fatalf("expected a plain play (not an enqueue) on an idle player, got %+v", queued)
	}

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if !hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the session did not end after the last sentence")
	}
}

func TestController_FailedChunkEndsSessionWhenPlayerIsIdle(t *testing.T) {
	c, commands, server := chunkedController(t, longReply)
	takeCommands(commands)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	res := nextChunk(t, c)
	res.err = fmt.Errorf("piper down")
	c.handleChunk(res)

	if !hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the session did not end after a failed chunk on an idle player")
	}

	if server.cleanups.Load() == 0 {
		t.Error("served files were not cleaned up")
	}
}

func TestController_StaleChunkIsDiscarded(t *testing.T) {
	c, commands, server := chunkedController(t, longReply)
	takeCommands(commands)

	res := nextChunk(t, c)
	c.endChunks()
	c.handleChunk(res)

	if got := playMediaCommands(takeCommands(commands)); len(got) != 0 {
		t.Errorf("a stale chunk was played: %+v", got)
	}

	if server.cleanups.Load() != 1 {
		t.Errorf("stale chunk cleanup ran %d times, want 1", server.cleanups.Load())
	}
}

func TestController_ShortReplyIsNotChunked(t *testing.T) {
	c, _, _ := chunkedController(t, "Sure thing. Done.")

	if c.chunking() {
		t.Error("a short reply should be spoken as one file")
	}
}
