package light

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type fakeController struct {
	phase    controller.LightPhase
	settings controller.LightSettings
	called   bool
	err      error
}

func (f *fakeController) SetLight(phase controller.LightPhase, settings controller.LightSettings) error {
	f.phase, f.settings, f.called = phase, settings, true

	return f.err
}

func TestTool_Execute(t *testing.T) {
	tests := []struct {
		name       string
		args       map[string]any
		wantResult string
		wantOn     bool
		wantBright *float32
		wantColor  *controller.RGB
		wantErr    bool
	}{
		{
			name:       "colour_and_brightness",
			args:       map[string]any{"color": "#FF8800", "brightness": float64(50)},
			wantResult: "Idle light set.",
			wantOn:     true, wantBright: f32(0.5), wantColor: &controller.RGB{R: 255, G: 136, B: 0},
		},
		{
			name:       "colour_only_without_hash",
			args:       map[string]any{"color": "00ff00"},
			wantResult: "Idle light set.",
			wantOn:     true, wantColor: &controller.RGB{G: 255},
		},
		{
			name:       "brightness_only",
			args:       map[string]any{"brightness": float64(10)},
			wantResult: "Idle light set.",
			wantOn:     true, wantBright: f32(0.1),
		},
		{name: "turn_on", args: map[string]any{"on": true}, wantResult: "Idle light turned on.", wantOn: true},
		{name: "turn_off", args: map[string]any{"on": false}, wantResult: "Idle light turned off."},
		{name: "off_with_colour", args: map[string]any{"on": false, "color": "#FF0000"}, wantErr: true},
		{name: "no_arguments", args: map[string]any{}, wantErr: true},
		{name: "colour_name", args: map[string]any{"color": "orange"}, wantErr: true},
		{name: "colour_too_short", args: map[string]any{"color": "#12345"}, wantErr: true},
		{name: "colour_not_hex", args: map[string]any{"color": "#GGGGGG"}, wantErr: true},
		{name: "colour_not_text", args: map[string]any{"color": float64(5)}, wantErr: true},
		{name: "brightness_above", args: map[string]any{"brightness": float64(101)}, wantErr: true},
		{name: "brightness_below", args: map[string]any{"brightness": float64(-1)}, wantErr: true},
		{name: "brightness_not_a_number", args: map[string]any{"brightness": "bright"}, wantErr: true},
		{name: "on_not_a_bool", args: map[string]any{"on": "yes"}, wantErr: true},
		{name: "null_color_with_on", args: map[string]any{"color": nil, "on": true}, wantResult: "Idle light turned on.", wantOn: true},
		{name: "null_brightness_with_on", args: map[string]any{"brightness": nil, "on": true}, wantResult: "Idle light turned on.", wantOn: true},
		{name: "null_on_with_colour", args: map[string]any{"on": nil, "color": "#0000FF"}, wantResult: "Idle light set.", wantOn: true, wantColor: &controller.RGB{B: 255}},
		{name: "null_phase_is_idle", args: map[string]any{"phase": nil, "on": false}, wantResult: "Idle light turned off."},
		{name: "all_null", args: map[string]any{"on": nil, "color": nil, "brightness": nil}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeController{}

			result, err := NewTool(fake).Execute(context.Background(), tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr {
				if fake.called {
					t.Error("a rejected call must not reach the controller")
				}

				return
			}

			if result != tt.wantResult {
				t.Errorf("result = %q, want %q", result, tt.wantResult)
			}

			if fake.settings.On != tt.wantOn {
				t.Errorf("On = %v, want %v", fake.settings.On, tt.wantOn)
			}

			if !equalPtr(fake.settings.Brightness, tt.wantBright) {
				t.Errorf("Brightness = %v, want %v", deref(fake.settings.Brightness), deref(tt.wantBright))
			}

			if !equalPtr(fake.settings.Color, tt.wantColor) {
				t.Errorf("Color = %v, want %v", fake.settings.Color, tt.wantColor)
			}
		})
	}
}

func TestTool_ReportsControllerError(t *testing.T) {
	wantErr := errors.New("no light")

	_, err := NewTool(&fakeController{err: wantErr}).Execute(context.Background(), map[string]any{"on": true})
	if !errors.Is(err, wantErr) {
		t.Errorf("Execute() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestTool_SchemaOffersAllControls(t *testing.T) {
	tool := NewTool(&fakeController{})

	props, ok := tool.Parameters()["properties"].(map[string]any)
	if !ok {
		t.Fatal("Parameters() has no properties")
	}

	for _, name := range []string{"phase", "on", "color", "brightness"} {
		if _, ok := props[name]; !ok {
			t.Errorf("property %q missing", name)
		}
	}

	if tool.Name() != "set_light" {
		t.Errorf("Name() = %q, want set_light", tool.Name())
	}
}

func f32(v float32) *float32 {
	return &v
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}

	return *p
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

func TestTool_PhaseSelectsTheLight(t *testing.T) {
	tests := []struct {
		name      string
		args      map[string]any
		wantPhase controller.LightPhase
		wantErr   bool
	}{
		{"defaults_to_idle", map[string]any{"color": "#FF0000"}, controller.LightIdle, false},
		{"thinking", map[string]any{"phase": "thinking", "color": "#FF0000"}, controller.LightThinking, false},
		{"listening", map[string]any{"phase": "listening", "on": false}, controller.LightListening, false},
		{"reply", map[string]any{"phase": "reply", "brightness": float64(40)}, controller.LightReply, false},
		{"unknown_phase", map[string]any{"phase": "dancing", "color": "#FF0000"}, "", true},
		{"phase_not_text", map[string]any{"phase": float64(1), "color": "#FF0000"}, "", true},
		{"phase_alone_changes_nothing", map[string]any{"phase": "idle"}, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeController{}

			result, err := NewTool(fake).Execute(context.Background(), tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr {
				if fake.called {
					t.Error("a rejected call must not reach the controller")
				}

				return
			}

			if fake.phase != tt.wantPhase {
				t.Errorf("phase = %q, want %q", fake.phase, tt.wantPhase)
			}

			if !strings.HasPrefix(strings.ToLower(result), string(tt.wantPhase)+" light ") {
				t.Errorf("result = %q, want it to name the %s light", result, tt.wantPhase)
			}
		})
	}
}

func TestTool_IsSpokenDirectly(t *testing.T) {
	direct, ok := NewTool(&fakeController{}).(llm.DirectReplier)
	if !ok || !direct.Direct() {
		t.Error("the result should be spoken directly")
	}
}
