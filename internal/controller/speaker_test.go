package controller

import (
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

func TestController_ControlSpeakerSendsTheMatchingAction(t *testing.T) {
	want := map[SpeakerAction]esphome.MediaPlayerAction{
		SpeakerStop:   esphome.MediaPlayerStop,
		SpeakerMute:   esphome.MediaPlayerMute,
		SpeakerUnmute: esphome.MediaPlayerUnmute,
	}

	if len(SpeakerActions()) != len(want) {
		t.Fatalf("SpeakerActions() = %v, want %d actions", SpeakerActions(), len(want))
	}

	for _, action := range SpeakerActions() {
		t.Run(string(action), func(t *testing.T) {
			c, commands := volumeController(7, 2)

			if err := c.ControlSpeaker(action); err != nil {
				t.Fatal(err)
			}

			got := drainCommands(commands)
			if len(got) != 1 || got[0].Type != esphome.CommandMediaPlayerControl ||
				got[0].Payload != (esphome.MediaPlayerControlPayload{Key: 7, Action: want[action]}) {
				t.Errorf("commands = %+v, want one %v command for key 7", got, want[action])
			}
		})
	}
}

func TestController_ControlSpeakerRejectsUnknownAction(t *testing.T) {
	c, commands := volumeController(7, 2)

	for _, action := range []SpeakerAction{"explode", "pause", "resume"} {
		if err := c.ControlSpeaker(action); !errors.Is(err, ErrInvalidSpeakerAction) {
			t.Errorf("%s: error = %v, want ErrInvalidSpeakerAction", action, err)
		}
	}

	if len(commands) != 0 {
		t.Error("an unknown action must not reach the device")
	}
}

func TestController_ControlSpeakerNeedsAMediaPlayer(t *testing.T) {
	c, commands := volumeController(0, 2)

	if err := c.ControlSpeaker(SpeakerMute); !errors.Is(err, ErrNoMediaPlayer) {
		t.Errorf("error = %v, want ErrNoMediaPlayer", err)
	}

	if len(commands) != 0 {
		t.Error("nothing may be sent without a media player")
	}
}

func TestController_ControlSpeakerDoesNotBlockWhenQueueIsFull(t *testing.T) {
	c, _ := volumeController(7, 1)

	if err := c.ControlSpeaker(SpeakerMute); err != nil {
		t.Fatal(err)
	}

	if err := c.ControlSpeaker(SpeakerMute); !errors.Is(err, ErrCommandQueueFull) {
		t.Errorf("error = %v, want ErrCommandQueueFull", err)
	}
}

func TestController_OnlyStopSignalsRun(t *testing.T) {
	c, _ := volumeController(7, 8)

	for _, action := range []SpeakerAction{SpeakerMute, SpeakerUnmute} {
		if err := c.ControlSpeaker(action); err != nil {
			t.Fatal(err)
		}
	}

	if len(c.speakerStops) != 0 {
		t.Error("only stop may signal Run")
	}

	if err := c.ControlSpeaker(SpeakerStop); err != nil {
		t.Fatal(err)
	}

	if len(c.speakerStops) != 1 {
		t.Error("stop must signal Run")
	}

	if err := c.ControlSpeaker(SpeakerStop); err != nil {
		t.Errorf("a second stop while one is pending failed: %v", err)
	}
}

func TestController_StopCancelsTheRestOfAChunkedReply(t *testing.T) {
	c, commands, _ := chunkedController(t, longReply)
	takeCommands(commands)

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_PLAYING"})

	if !c.chunking() {
		t.Fatal("the reply should still have chunks to come")
	}

	if err := c.ControlSpeaker(SpeakerStop); err != nil {
		t.Fatal(err)
	}

	c.handleSpeakerStop()

	if c.chunking() {
		t.Error("stop must cancel the rest of the reply")
	}

	stale := chunkResult{token: c.chunkToken - 1, url: "http://x/late.wav", cleanup: func() {}, last: true}
	c.handleChunk(stale)

	if played := playMediaCommands(takeCommands(commands)); len(played) != 0 {
		t.Errorf("a chunk finishing after stop was played: %+v", played)
	}

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})

	if !hasCommand(takeCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the session must end once the stopped speaker reports idle")
	}
}
