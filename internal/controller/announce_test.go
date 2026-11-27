package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

const testMediaPlayerKey = 7

// announceController returns an idle controller wired to a fake media player with key
// testMediaPlayerKey. Its channels are unbuffered so tests can feed events to Run.
func announceController(t *testing.T) (
	c *Controller,
	commands chan esphome.Command,
	wavServer *fakeWAVServer,
	voiceEvents chan esphome.VoiceAssistantEvent,
	mediaEvents chan esphome.MediaPlayerEvent,
) {
	t.Helper()

	commands = make(chan esphome.Command, 16)
	voiceEvents = make(chan esphome.VoiceAssistantEvent)
	mediaEvents = make(chan esphome.MediaPlayerEvent)
	wavServer = &fakeWAVServer{url: "http://x/announce.wav"}
	c = New(Config{
		STT:            &fakeTranscriber{},
		TTSSynthesizer: fakeSynthesizer{audio: testAudio},
		WAVServer:      wavServer,
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, voiceEvents, nil, mediaEvents, commands, func() uint32 { return testMediaPlayerKey })

	return c, commands, wavServer, voiceEvents, mediaEvents
}

// pumpAnnouncements does what Run does for announcements, without a goroutine: it moves
// queued requests into the pending queue and starts what may start.
func pumpAnnouncements(c *Controller) {
	for {
		select {
		case text := <-c.announceRequests:
			c.enqueueAnnouncement(text)
		default:
			c.drainAnnouncements()

			return
		}
	}
}

func mustSpeak(t *testing.T, c *Controller, text string) {
	t.Helper()

	if err := c.Speak(context.Background(), text); err != nil {
		t.Fatalf("Speak(%q) error = %v", text, err)
	}
}

// receiveCommand returns the next command or fails when none arrives before the deadline.
func receiveCommand(t *testing.T, commands <-chan esphome.Command) esphome.Command {
	t.Helper()

	select {
	case cmd := <-commands:
		return cmd
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a command")

		return esphome.Command{}
	}
}

func requirePlayMedia(t *testing.T, cmd esphome.Command, wantURL string) {
	t.Helper()

	if cmd.Type != esphome.CommandPlayMedia {
		t.Fatalf("command type = %v, want CommandPlayMedia", cmd.Type)
	}
	payload, ok := cmd.Payload.(esphome.PlayMediaPayload)
	if !ok {
		t.Fatalf("payload type = %T, want PlayMediaPayload", cmd.Payload)
	}
	if payload.Key != testMediaPlayerKey || payload.URL != wantURL {
		t.Errorf("payload = %+v, want key %d and URL %q", payload, testMediaPlayerKey, wantURL)
	}
}

func TestController_SpeakEnqueuesWithoutBlocking(t *testing.T) {
	c, _, _, _, _ := announceController(t)

	for i := range cap(c.announceRequests) {
		if err := c.Speak(context.Background(), "hello"); err != nil {
			t.Fatalf("Speak #%d error = %v", i, err)
		}
	}

	// Nothing reads the queue, so a blocking Speak would hang this test.
	if err := c.Speak(context.Background(), "one too many"); !errors.Is(err, ErrAnnounceQueueFull) {
		t.Errorf("Speak on a full queue error = %v, want ErrAnnounceQueueFull", err)
	}
}

func TestController_SpeakRejectsEmptyText(t *testing.T) {
	c, _, _, _, _ := announceController(t)

	for _, text := range []string{"", " ", "\n\t "} {
		if err := c.Speak(context.Background(), text); err == nil {
			t.Errorf("Speak(%q) error = nil, want an error", text)
		}
	}
	if len(c.announceRequests) != 0 {
		t.Error("empty text was queued")
	}
}

func TestController_SpeakHonoursContext(t *testing.T) {
	c, _, _, _, _ := announceController(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := c.Speak(ctx, "hello"); !errors.Is(err, context.Canceled) {
		t.Errorf("Speak with a cancelled context error = %v, want context.Canceled", err)
	}
}

func TestController_IdleControllerPlaysAnnouncement(t *testing.T) {
	c, commands, _, _, _ := announceController(t)
	stop := runController(c)

	mustSpeak(t, c, "hello there")
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")
	stop()

	for _, cmd := range drainCommands(commands) {
		t.Errorf("unexpected extra command %v: announcements send only the play-media command", cmd.Type)
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v: announcements do not change the phase", c.phase, PhaseIdle)
	}
}

func TestController_AnnouncementWaitsWhileBusyThenPlays(t *testing.T) {
	tests := []struct {
		name string
		busy func(c *Controller)
	}{
		{"listening", func(c *Controller) { c.phase = PhaseListening }},
		{"thinking", func(c *Controller) { c.phase = PhaseThinking }},
		{"replying", func(c *Controller) { c.phase = PhaseReply }},
		{"playback_pending", func(c *Controller) { c.ttsCleanup = func() {} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, commands, _, _, _ := announceController(t)
			tt.busy(c)

			mustSpeak(t, c, "hello")
			pumpAnnouncements(c)

			if len(commands) != 0 {
				t.Fatalf("a busy controller sent %d commands, want none", len(commands))
			}
			if len(c.pendingAnnouncements) != 1 {
				t.Fatalf("pending announcements = %d, want 1", len(c.pendingAnnouncements))
			}

			c.phase = PhaseIdle
			c.ttsCleanup = nil
			pumpAnnouncements(c)

			requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")
		})
	}
}

func TestController_AnnouncementPlaysAfterReturningToIdleInRun(t *testing.T) {
	c, commands, _, voiceEvents, _ := announceController(t)
	c.phase = PhaseListening
	stop := runController(c)
	defer stop()

	mustSpeak(t, c, "hello")
	voiceEvents <- esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseIdle}

	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")
}

func TestController_ExpiredAnnouncementIsDropped(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	c.config.AnnounceQueueTimeout = 10 * time.Millisecond
	c.phase = PhaseListening

	mustSpeak(t, c, "hello")
	pumpAnnouncements(c)

	select {
	case <-c.announceExpiry():
	case <-time.After(5 * time.Second):
		t.Fatal("the expiry timer never fired")
	}
	c.handleAnnounceExpiry()

	if len(c.pendingAnnouncements) != 0 {
		t.Errorf("pending announcements = %d, want 0 after expiry", len(c.pendingAnnouncements))
	}
	if c.announceExpiry() != nil {
		t.Error("expiry timer still armed with nothing pending")
	}

	c.phase = PhaseIdle
	pumpAnnouncements(c)

	if len(commands) != 0 || wavServer.path != "" {
		t.Error("an expired announcement was played")
	}
}

func TestController_PendingAnnouncementsAreBounded(t *testing.T) {
	c, commands, _, _, _ := announceController(t)
	c.phase = PhaseListening

	for _, text := range []string{"one", "two", "three", "four"} {
		c.enqueueAnnouncement(text)
	}

	if len(c.pendingAnnouncements) != maxPendingAnnouncements {
		t.Fatalf("pending announcements = %d, want %d", len(c.pendingAnnouncements), maxPendingAnnouncements)
	}
	if got := c.pendingAnnouncements[0].text; got != "two" {
		t.Errorf("oldest pending = %q, want %q: the oldest should be dropped", got, "two")
	}
	if len(commands) != 0 {
		t.Error("a busy controller sent a command")
	}
}

func TestController_NextAnnouncementStartsAfterPlaybackEnds(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)

	mustSpeak(t, c, "first")
	mustSpeak(t, c, "second")
	pumpAnnouncements(c)
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

	if len(commands) != 0 {
		t.Fatal("a second announcement started while the first was playing")
	}

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_PLAYING"})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})
	pumpAnnouncements(c)

	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")
	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1 (the first announcement)", got)
	}
}

func TestController_MediaIdleAfterAnnouncementCleansUpWithoutEnd(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	mustSpeak(t, c, "hello")
	pumpAnnouncements(c)
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_PLAYING"})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("an announcement ended a voice assistant session that never started")
	}
	if c.ttsCleanup != nil || c.playbackTimer != nil || c.announcing {
		t.Error("announcement playback state was not cleared")
	}
}

func TestController_AnnouncementPlaybackTimeoutCleansUpWithoutEnd(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	c.config.PlaybackTimeout = 10 * time.Millisecond
	mustSpeak(t, c, "hello")
	pumpAnnouncements(c)
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

	select {
	case <-c.playbackTimeout():
	case <-time.After(5 * time.Second):
		t.Fatal("the playback timer never fired")
	}
	c.handlePlaybackTimeout()

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the playback timeout ended a voice assistant session that never started")
	}
	if c.ttsCleanup != nil || c.announcing {
		t.Error("announcement playback state was not cleared")
	}
}

func TestController_WakeWordDuringAnnouncementCleansUp(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	mustSpeak(t, c, "playing")
	mustSpeak(t, c, "queued")
	pumpAnnouncements(c)
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseListening})

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
	if c.announcing || c.playbackTimer != nil || c.ttsCleanup != nil {
		t.Error("announcement playback state was not cleared when listening started")
	}
	if len(c.pendingAnnouncements) != 1 {
		t.Errorf("pending announcements = %d, want 1: queued ones wait out the voice exchange", len(c.pendingAnnouncements))
	}

	// The wake word leaves the controller listening, so the queued one must not start.
	pumpAnnouncements(c)
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times in total, want 1", got)
	}
	for _, cmd := range drainCommands(commands) {
		if cmd.Type == esphome.CommandPlayMedia || cmd.Type == esphome.CommandVoiceAssistantEnd {
			t.Errorf("unexpected command %v after the wake word", cmd.Type)
		}
	}
}

func TestController_ZeroMediaPlayerKeyDropsAnnouncement(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	c.getMediaPlayerKey = func() uint32 { return 0 }

	mustSpeak(t, c, "hello")
	pumpAnnouncements(c)

	if len(commands) != 0 {
		t.Error("an announcement was sent without a media player key")
	}
	if len(c.pendingAnnouncements) != 0 {
		t.Errorf("pending announcements = %d, want 0: the announcement should be dropped", len(c.pendingAnnouncements))
	}
	if c.ttsCleanup != nil || c.announcing || c.playbackTimer != nil {
		t.Error("playback state set for a dropped announcement")
	}
	if wavServer.path != "" {
		t.Error("audio was synthesized for an announcement that cannot be played")
	}
}

func mediaState(state string) esphome.MediaPlayerEvent {
	return esphome.MediaPlayerEvent{State: state}
}

func TestController_IdleBeforePlaybackStartedIsIgnoredForAnnouncement(t *testing.T) {
	c, commands, wavServer, _, _ := announceController(t)
	mustSpeak(t, c, "hello")
	mustSpeak(t, c, "second")
	pumpAnnouncements(c)
	requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

	// A volume or mute report can still say IDLE before the device fetched the file.
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))
	pumpAnnouncements(c)

	if got := wavServer.cleanups.Load(); got != 0 {
		t.Errorf("cleanup ran %d times on a leading idle, want 0", got)
	}
	if c.ttsCleanup == nil || c.playbackTimer == nil || !c.announcing {
		t.Error("the announcement's playback state was cleared by a leading idle")
	}
	if len(commands) != 0 {
		t.Error("the next announcement replaced the one still starting")
	}
}

func TestController_IdleBeforePlaybackStartedIsIgnoredForReply(t *testing.T) {
	c, commands, wavServer := spokenReplyController(t, time.Minute)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if got := wavServer.cleanups.Load(); got != 0 {
		t.Errorf("cleanup ran %d times on a leading idle, want 0", got)
	}
	if c.ttsCleanup == nil || c.playbackTimer == nil {
		t.Error("the reply's playback state was cleared by a leading idle")
	}
	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("a leading idle ended the voice session")
	}
}

func TestController_IdleAfterPlaybackStartedEndsAnnouncement(t *testing.T) {
	for _, started := range []string{"MEDIA_PLAYER_STATE_ANNOUNCING", "MEDIA_PLAYER_STATE_PLAYING"} {
		t.Run(started, func(t *testing.T) {
			c, commands, wavServer, _, _ := announceController(t)
			mustSpeak(t, c, "hello")
			pumpAnnouncements(c)
			requirePlayMedia(t, receiveCommand(t, commands), "http://x/announce.wav")

			c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))
			c.handleMediaPlayerEvent(mediaState(started))
			c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

			if got := wavServer.cleanups.Load(); got != 1 {
				t.Errorf("cleanup ran %d times, want 1", got)
			}
			if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
				t.Error("an announcement ended a voice assistant session that never started")
			}
			if c.ttsCleanup != nil || c.playbackTimer != nil || c.announcing || c.playbackSeen {
				t.Error("announcement playback state was not cleared")
			}
		})
	}
}

func TestController_IdleAfterPlaybackStartedEndsReplyAndSendsEnd(t *testing.T) {
	c, commands, wavServer := spokenReplyController(t, time.Minute)

	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_PLAYING"))
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the reply's playback ended without CommandVoiceAssistantEnd")
	}
	if c.ttsCleanup != nil || c.playbackTimer != nil || c.playbackSeen {
		t.Error("reply playback state was not cleared")
	}
}

func TestController_PlaybackTimeoutStillEndsWhenNoStateSeen(t *testing.T) {
	c, commands, wavServer := spokenReplyController(t, 10*time.Millisecond)
	c.handleMediaPlayerEvent(mediaState("MEDIA_PLAYER_STATE_IDLE"))

	select {
	case <-c.playbackTimeout():
	case <-time.After(5 * time.Second):
		t.Fatal("the playback timer never fired")
	}
	c.handlePlaybackTimeout()

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the playback timeout did not end the voice session")
	}
	if c.playbackSeen {
		t.Error("playbackSeen still set after the timeout")
	}
}
