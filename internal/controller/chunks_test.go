package controller

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

const longReply = "The weather in Amsterdam today is mostly sunny with a light breeze from the west. " +
	"Tomorrow it will be cloudy with some rain expected in the afternoon."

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

func chunkedController(t *testing.T, reply string) (*Controller, chan esphome.Command, *syncWAVServer) {
	t.Helper()

	commands := make(chan esphome.Command, 32)
	server := &syncWAVServer{}
	c := New(Config{
		ChunkedTTS:      true,
		PlaybackTimeout: time.Minute,
		TTSSynthesizer:  fakeSynthesizer{audio: testAudio},
		WAVServer:       server,
		StoragePath:     t.TempDir(),
	}, nil, nil, nil, commands, func() uint32 { return testMediaPlayerKey })
	c.phase = PhaseThinking
	c.llmResponse = reply

	c.handleReplyStart()
	t.Cleanup(c.endChunks)

	return c, commands, server
}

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

func TestController_IdleBeforePlaybackStartsDoesNotReplaceTheFirstSentence(t *testing.T) {
	c, commands, _ := chunkedController(t, longReply)
	takeCommands(commands)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))
	c.handleChunk(nextChunk(t, c))

	queued := playMediaCommands(takeCommands(commands))
	if len(queued) != 1 || !queued[0].Enqueue {
		t.Fatalf("expected the second sentence to be enqueued behind the first, got %+v", queued)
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

func announcementController(t *testing.T, chunked bool) (*Controller, chan esphome.Command, *syncWAVServer) {
	t.Helper()

	commands := make(chan esphome.Command, 32)
	server := &syncWAVServer{}
	c := New(Config{
		ChunkedTTS:      chunked,
		PlaybackTimeout: time.Minute,
		TTSSynthesizer:  fakeSynthesizer{audio: testAudio},
		WAVServer:       server,
		StoragePath:     t.TempDir(),
	}, nil, nil, nil, commands, func() uint32 { return testMediaPlayerKey })
	t.Cleanup(c.endChunks)

	return c, commands, server
}

func TestController_ChunkedAnnouncementSpeaksFirstSentenceThenEnqueuesTheRest(t *testing.T) {
	c, commands, server := announcementController(t, true)

	c.startAnnouncement(longReply)

	first := playMediaCommands(takeCommands(commands))
	if len(first) != 1 || first[0].Enqueue || first[0].Key != testMediaPlayerKey {
		t.Fatalf("expected one plain play of the first sentence, got %+v", first)
	}

	if !c.announcing || !c.chunking() {
		t.Fatalf("announcing = %v, chunking = %v, want both while the rest is pending", c.announcing, c.chunking())
	}

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleChunk(nextChunk(t, c))

	queued := playMediaCommands(takeCommands(commands))
	if len(queued) != 1 || !queued[0].Enqueue || queued[0].URL == first[0].URL {
		t.Fatalf("expected one enqueued play of the second sentence, got %+v", queued)
	}

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("an announcement must not end a voice session")
	}

	if got := server.cleanups.Load(); got != 2 {
		t.Errorf("cleanup ran %d times, want 2", got)
	}

	if c.announcing || c.chunking() || c.ttsCleanup != nil {
		t.Error("announcement state was not cleared")
	}
}

func TestController_AnnouncementIsNotChunkedWhenShortOrWhenChunkingIsOff(t *testing.T) {
	tests := map[string]struct {
		chunked bool
		text    string
	}{
		"short_text":        {true, "Hello there."},
		"chunking_disabled": {false, longReply},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, commands, server := announcementController(t, tt.chunked)

			c.startAnnouncement(tt.text)

			if played := playMediaCommands(takeCommands(commands)); len(played) != 1 {
				t.Fatalf("expected one play, got %+v", played)
			}

			if c.chunking() {
				t.Error("nothing should be pending after a single-file announcement")
			}

			if server.served != 1 {
				t.Errorf("%d files synthesized, want 1", server.served)
			}
		})
	}
}

func TestController_PlaybackTimeoutWaitsForTheAudioToFinish(t *testing.T) {
	const margin = 5 * time.Millisecond

	long := tts.Audio{PCM: make([]byte, 22050*2*2), SampleRate: 22050, BitDepth: 16, Channels: 1}

	tests := map[string]struct {
		audio     tts.Audio
		wantFires bool
	}{
		"short_audio_ends_after_the_margin": {testAudio, true},
		"long_audio_gets_its_own_length":    {long, false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := New(Config{
				PlaybackTimeout: margin,
				TTSSynthesizer:  fakeSynthesizer{audio: tt.audio},
				WAVServer:       &syncWAVServer{},
				StoragePath:     t.TempDir(),
			}, nil, nil, nil, make(chan esphome.Command, 8), func() uint32 { return testMediaPlayerKey })

			c.startAnnouncement("Hello there.")
			t.Cleanup(c.stopPlaybackTimer)

			select {
			case <-c.playbackTimer.C:
				if !tt.wantFires {
					t.Error("the timeout fired while the audio was still playing")
				}
			case <-time.After(100 * time.Millisecond):
				if tt.wantFires {
					t.Error("the timeout did not fire for a short clip")
				}
			}
		})
	}
}

func TestController_ChunkedPlaybackTimeoutCountsAllQueuedAudio(t *testing.T) {
	const (
		chunkAudio = 300 * time.Millisecond
		margin     = 50 * time.Millisecond
	)

	// 22050 samples a second, 2 bytes each.
	audio := tts.Audio{PCM: make([]byte, 22050*2*3/10), SampleRate: 22050, BitDepth: 16, Channels: 1}
	reply := longReply + " The day after that the sun returns and the wind turns round to the south east."

	commands := make(chan esphome.Command, 32)
	c := New(Config{
		ChunkedTTS:      true,
		PlaybackTimeout: margin,
		TTSSynthesizer:  fakeSynthesizer{audio: audio},
		WAVServer:       &syncWAVServer{},
		StoragePath:     t.TempDir(),
	}, nil, nil, nil, commands, func() uint32 { return testMediaPlayerKey })
	c.phase = PhaseThinking
	c.llmResponse = reply

	started := time.Now()
	c.handleReplyStart()
	t.Cleanup(c.endChunks)
	t.Cleanup(c.stopPlaybackTimer)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	for range 2 {
		c.handleChunk(nextChunk(t, c))
	}

	if got := len(playMediaCommands(takeCommands(commands))); got != 2 {
		t.Fatalf("%d chunks queued, want 2", got)
	}

	// Three pieces of audio play back to back, so the timeout may not fire before all three end.
	earliest := started.Add(3*chunkAudio + margin)
	select {
	case <-c.playbackTimer.C:
		if fired := time.Now(); fired.Before(earliest) {
			t.Errorf("the timeout fired %v after the reply started, before the queued audio ended (%v)",
				fired.Sub(started), earliest.Sub(started))
		}
	case <-time.After(5 * time.Second):
		t.Error("the timeout never fired")
	}
}

// cancellingSynthesizer cancels the chunk context during its first synthesis, the way
// endChunks does when the session ends while a chunk is being synthesized.
type cancellingSynthesizer struct {
	cancel func()
	calls  atomic.Int32
}

func (s *cancellingSynthesizer) Synthesize(_ context.Context, _ string) (tts.Audio, error) {
	if s.calls.Add(1) == 1 {
		s.cancel()
	}

	return testAudio, nil
}

func (s *cancellingSynthesizer) Close() error { return nil }

func TestController_CancelledChunksStopSynthesizing(t *testing.T) {
	// Without the check, the loop's select picks the buffered send or ctx.Done() at random, so one
	// run would miss the bug half the time. Twenty runs miss it about once in a million.
	for run := range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		synthesizer := &cancellingSynthesizer{cancel: cancel}
		c := New(Config{
			ChunkedTTS:     true,
			TTSSynthesizer: synthesizer,
			WAVServer:      &syncWAVServer{},
			StoragePath:    t.TempDir(),
		}, nil, nil, nil, make(chan esphome.Command, 1), func() uint32 { return testMediaPlayerKey })

		c.synthesizeChunks(ctx, c.chunkToken, []string{"one.", "two.", "three.", "four.", "five."})

		if got := synthesizer.calls.Load(); got != 1 {
			t.Fatalf("run %d: synthesized %d chunks after the cancel, want 1 (the one in flight)",
				run, got)
		}
	}
}
