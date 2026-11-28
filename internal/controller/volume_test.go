package controller

import (
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

func volumeController(key uint32, buffer int) (*Controller, chan esphome.Command) {
	commands := make(chan esphome.Command, buffer)
	c := New(Config{}, nil, nil, nil, commands, func() uint32 { return key })

	return c, commands
}

func TestController_VolumeNeedsAMediaPlayer(t *testing.T) {
	c, commands := volumeController(0, 4)

	for name, call := range map[string]func() error{
		"set":  func() error { return c.SetVolume(0.5) },
		"up":   c.IncreaseVolume,
		"down": c.DecreaseVolume,
	} {
		if err := call(); !errors.Is(err, ErrNoMediaPlayer) {
			t.Errorf("%s: error = %v, want ErrNoMediaPlayer", name, err)
		}
	}

	if len(commands) != 0 {
		t.Errorf("%d commands sent without a media player", len(commands))
	}
}

func TestController_VolumeSendsCommands(t *testing.T) {
	c, commands := volumeController(7, 4)

	if err := c.SetVolume(0.5); err != nil {
		t.Fatal(err)
	}

	if err := c.IncreaseVolume(); err != nil {
		t.Fatal(err)
	}

	if err := c.DecreaseVolume(); err != nil {
		t.Fatal(err)
	}

	got := drainCommands(commands)
	if len(got) != 3 || got[0].Type != esphome.CommandVolumeSet ||
		got[1].Type != esphome.CommandVolumeUp || got[2].Type != esphome.CommandVolumeDown {
		t.Fatalf("commands = %+v, want set, up, down", got)
	}

	if payload, ok := got[0].Payload.(esphome.VolumeSetPayload); !ok || payload.Key != 7 || payload.Level != 0.5 {
		t.Errorf("set payload = %+v, want key 7 level 0.5", got[0].Payload)
	}
}

func TestController_VolumeDoesNotBlockWhenQueueIsFull(t *testing.T) {
	c, _ := volumeController(7, 1)

	if err := c.IncreaseVolume(); err != nil {
		t.Fatal(err)
	}

	if err := c.IncreaseVolume(); !errors.Is(err, ErrCommandQueueFull) {
		t.Errorf("error = %v, want ErrCommandQueueFull", err)
	}
}

func TestController_VolumeReportsWhatTheDeviceSent(t *testing.T) {
	events := make(chan esphome.MediaPlayerEvent)
	c := New(Config{}, nil, nil, events, make(chan esphome.Command, 1), func() uint32 { return 7 })

	if _, _, known := c.Volume(); known {
		t.Fatal("volume known before the device sent any state")
	}

	stop := runController(c)
	defer stop()

	events <- esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE", Volume: 0.4, Muted: true}
	events <- esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE", Volume: 0.6, Muted: false}
	events <- esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE", Volume: 0.6, Muted: false}

	level, muted, known := c.Volume()
	if !known || level != 0.6 || muted {
		t.Errorf("Volume() = %v, %v, %v, want 0.6, false, true", level, muted, known)
	}
}
