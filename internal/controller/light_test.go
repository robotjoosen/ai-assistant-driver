package controller

import (
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

var lightKeys = map[string]uint32{
	"Idle light":      5,
	"Listening light": 6,
	"Thinking light":  7,
	"Reply light":     8,
}

func lightController(keys map[string]uint32, buffer int) (*Controller, chan esphome.Command) {
	commands := make(chan esphome.Command, buffer)
	c := New(Config{LightKey: func(name string) uint32 { return keys[name] }}, nil, nil, nil, commands, nil)

	return c, commands
}

func ptr[T any](v T) *T {
	return &v
}

func TestController_SetLightSendsCommand(t *testing.T) {
	c, commands := lightController(lightKeys, 2)

	err := c.SetLight(LightIdle, LightSettings{On: true, Brightness: ptr(float32(0.5)), Color: &RGB{R: 255, G: 51, B: 0}})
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

func TestController_EachPhaseUsesItsOwnLight(t *testing.T) {
	want := map[LightPhase]uint32{LightIdle: 5, LightListening: 6, LightThinking: 7, LightReply: 8}

	if len(LightPhases()) != len(want) {
		t.Fatalf("LightPhases() = %v, want %d phases", LightPhases(), len(want))
	}

	for _, phase := range LightPhases() {
		t.Run(string(phase), func(t *testing.T) {
			c, commands := lightController(lightKeys, 2)

			if err := c.SetLight(phase, LightSettings{On: true}); err != nil {
				t.Fatal(err)
			}

			got := drainCommands(commands)
			if len(got) != 1 || got[0].Payload != (esphome.LightPayload{Key: want[phase], On: true}) {
				t.Errorf("commands = %+v, want key %d", got, want[phase])
			}
		})
	}
}

func TestController_SetLightOffSendsOnlyOff(t *testing.T) {
	c, commands := lightController(lightKeys, 2)

	if err := c.SetLight(LightIdle, LightSettings{}); err != nil {
		t.Fatal(err)
	}

	got := drainCommands(commands)
	if len(got) != 1 || got[0].Payload != (esphome.LightPayload{Key: 5}) {
		t.Errorf("commands = %+v, want one off payload", got)
	}
}

func TestController_SetLightNeedsTheLightToBeKnown(t *testing.T) {
	unknown, unknownCommands := lightController(nil, 2)
	unconfigured := New(Config{}, nil, nil, nil, make(chan esphome.Command, 2), nil)

	for name, c := range map[string]*Controller{"not_listed": unknown, "no_accessor": unconfigured} {
		if err := c.SetLight(LightIdle, LightSettings{On: true}); !errors.Is(err, ErrNoLight) {
			t.Errorf("%s: error = %v, want ErrNoLight", name, err)
		}
	}

	if len(unknownCommands) != 0 {
		t.Errorf("%d commands sent without a light", len(unknownCommands))
	}
}

func TestController_SetLightRejectsUnknownPhase(t *testing.T) {
	c, commands := lightController(lightKeys, 2)

	if err := c.SetLight("dancing", LightSettings{On: true}); !errors.Is(err, ErrInvalidLight) {
		t.Errorf("error = %v, want ErrInvalidLight", err)
	}

	if len(commands) != 0 {
		t.Error("an unknown phase must not reach the device")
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
			c, commands := lightController(lightKeys, 2)

			if err := c.SetLight(LightIdle, settings); !errors.Is(err, ErrInvalidLight) {
				t.Errorf("error = %v, want ErrInvalidLight", err)
			}

			if len(commands) != 0 {
				t.Error("an invalid setting must not reach the device")
			}
		})
	}
}

func TestController_SetLightDoesNotBlockWhenQueueIsFull(t *testing.T) {
	c, _ := lightController(lightKeys, 1)

	if err := c.SetLight(LightIdle, LightSettings{On: true}); err != nil {
		t.Fatal(err)
	}

	if err := c.SetLight(LightIdle, LightSettings{On: true}); !errors.Is(err, ErrCommandQueueFull) {
		t.Errorf("error = %v, want ErrCommandQueueFull", err)
	}
}
