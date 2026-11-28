package controller

import (
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

func lightController(key uint32, buffer int) (*Controller, chan esphome.Command) {
	commands := make(chan esphome.Command, buffer)
	c := New(Config{LightKey: func() uint32 { return key }}, nil, nil, nil, commands, nil)

	return c, commands
}

func ptr[T any](v T) *T {
	return &v
}

func TestController_SetLightSendsCommand(t *testing.T) {
	c, commands := lightController(5, 2)

	err := c.SetLight(LightSettings{On: true, Brightness: ptr(float32(0.5)), Color: &RGB{R: 255, G: 51, B: 0}})
	if err != nil {
		t.Fatal(err)
	}

	got := drainCommands(commands)
	if len(got) != 1 || got[0].Type != esphome.CommandLightSet {
		t.Fatalf("commands = %+v, want one light command", got)
	}

	want := esphome.LightPayload{
		Key: 5, On: true,
		HasBrightness: true, Brightness: 0.5,
		HasColor: true, Red: 1, Green: 0.2, Blue: 0,
	}
	if got[0].Payload != want {
		t.Errorf("payload = %+v, want %+v", got[0].Payload, want)
	}
}

func TestController_SetLightOffSendsOnlyOff(t *testing.T) {
	c, commands := lightController(5, 2)

	if err := c.SetLight(LightSettings{}); err != nil {
		t.Fatal(err)
	}

	got := drainCommands(commands)
	if len(got) != 1 || got[0].Payload != (esphome.LightPayload{Key: 5}) {
		t.Errorf("commands = %+v, want one off payload", got)
	}
}

func TestController_SetLightNeedsALight(t *testing.T) {
	unknown, unknownCommands := lightController(0, 2)
	unconfigured := New(Config{}, nil, nil, nil, make(chan esphome.Command, 2), nil)

	for name, c := range map[string]*Controller{"key_zero": unknown, "no_accessor": unconfigured} {
		if err := c.SetLight(LightSettings{On: true}); !errors.Is(err, ErrNoLight) {
			t.Errorf("%s: error = %v, want ErrNoLight", name, err)
		}
	}

	if len(unknownCommands) != 0 {
		t.Errorf("%d commands sent without a light", len(unknownCommands))
	}
}

func TestController_SetLightRejectsOutOfRange(t *testing.T) {
	tests := map[string]LightSettings{
		"brightness_above": {On: true, Brightness: ptr(float32(1.1))},
		"brightness_below": {On: true, Brightness: ptr(float32(-0.1))},
		"red_above":        {On: true, Color: &RGB{R: 256}},
		"green_below":      {On: true, Color: &RGB{G: -1}},
	}

	for name, settings := range tests {
		t.Run(name, func(t *testing.T) {
			c, commands := lightController(5, 2)

			if err := c.SetLight(settings); !errors.Is(err, ErrInvalidLight) {
				t.Errorf("error = %v, want ErrInvalidLight", err)
			}

			if len(commands) != 0 {
				t.Error("an invalid setting must not reach the device")
			}
		})
	}
}

func TestController_SetLightDoesNotBlockWhenQueueIsFull(t *testing.T) {
	c, _ := lightController(5, 1)

	if err := c.SetLight(LightSettings{On: true}); err != nil {
		t.Fatal(err)
	}

	if err := c.SetLight(LightSettings{On: true}); !errors.Is(err, ErrCommandQueueFull) {
		t.Errorf("error = %v, want ErrCommandQueueFull", err)
	}
}

const (
	statePlaying = "MEDIA_PLAYER_STATE_PLAYING"
	stateIdle    = "MEDIA_PLAYER_STATE_IDLE"
)

var deviceIdle = esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseIdle}

func requireLightCommands(t *testing.T, commands chan esphome.Command, want ...esphome.LightPayload) {
	t.Helper()

	var got []esphome.LightPayload

	for {
		select {
		case cmd := <-commands:
			payload, ok := cmd.Payload.(esphome.LightPayload)
			if !ok || cmd.Type != esphome.CommandLightSet {
				t.Fatalf("unexpected command %+v", cmd)
			}

			got = append(got, payload)
		default:
			if len(got) != len(want) {
				t.Fatalf("light commands = %+v, want %+v", got, want)
			}

			for i := range want {
				if got[i] != want[i] {
					t.Errorf("light command %d = %+v, want %+v", i, got[i], want[i])
				}
			}

			return
		}
	}
}

func TestController_RestoresLightWhenTheDeviceEndsAConversation(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{On: true, Color: &RGB{R: 255}, Brightness: ptr(float32(0.5))}); err != nil {
		t.Fatal(err)
	}

	set := esphome.LightPayload{Key: 5, On: true, HasColor: true, Red: 1, HasBrightness: true, Brightness: 0.5}
	requireLightCommands(t, commands, set)

	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands, set)
}

func TestController_RestoredLightKeepsEarlierColourAndBrightness(t *testing.T) {
	c, commands := lightController(5, 8)

	for _, settings := range []LightSettings{
		{On: true, Color: &RGB{R: 255}},
		{On: true, Brightness: ptr(float32(0.2))},
	} {
		if err := c.SetLight(settings); err != nil {
			t.Fatal(err)
		}
	}

	requireLightCommands(t, commands,
		esphome.LightPayload{Key: 5, On: true, HasColor: true, Red: 1},
		esphome.LightPayload{Key: 5, On: true, HasBrightness: true, Brightness: 0.2},
	)

	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands,
		esphome.LightPayload{Key: 5, On: true, HasColor: true, Red: 1, HasBrightness: true, Brightness: 0.2})
}

func TestController_RestoresLightBeingOff(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{}); err != nil {
		t.Fatal(err)
	}

	requireLightCommands(t, commands, esphome.LightPayload{Key: 5})

	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands, esphome.LightPayload{Key: 5})
}

func TestController_DoesNotRestoreALightNobodySet(t *testing.T) {
	c, commands := lightController(5, 8)

	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands)
}

func TestController_DoesNotRememberARejectedLight(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{On: true, Color: &RGB{R: 999}}); err == nil {
		t.Fatal("want an error")
	}

	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands)
}

func TestController_DoesNotRestoreLightWhileThinking(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{On: true}); err != nil {
		t.Fatal(err)
	}

	requireLightCommands(t, commands, esphome.LightPayload{Key: 5, On: true})

	c.phase = PhaseThinking
	c.handleVoiceAssistantEvent(deviceIdle)

	requireLightCommands(t, commands)
}

func TestController_RestoresLightWhenPlaybackEnds(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{On: true, Color: &RGB{B: 255}}); err != nil {
		t.Fatal(err)
	}

	set := esphome.LightPayload{Key: 5, On: true, HasColor: true, Blue: 1}
	requireLightCommands(t, commands, set)

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: stateIdle})
	requireLightCommands(t, commands)

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: statePlaying})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: stateIdle})
	requireLightCommands(t, commands, set)
}

func TestController_DoesNotRestoreLightMidReply(t *testing.T) {
	c, commands := lightController(5, 8)

	if err := c.SetLight(LightSettings{On: true}); err != nil {
		t.Fatal(err)
	}

	requireLightCommands(t, commands, esphome.LightPayload{Key: 5, On: true})

	c.phase = PhaseReply
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: statePlaying})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: stateIdle})

	requireLightCommands(t, commands)
}
