package light

import (
	"context"
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
)

type fakeController struct {
	settings controller.LightSettings
	called   bool
	err      error
}

func (f *fakeController) SetLight(settings controller.LightSettings) error {
	f.settings, f.called = settings, true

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
			wantResult: "light set to #FF8800 at 50% brightness",
			wantOn:     true, wantBright: f32(0.5), wantColor: &controller.RGB{R: 255, G: 136, B: 0},
		},
		{
			name:       "colour_only_without_hash",
			args:       map[string]any{"color": "00ff00"},
			wantResult: "light set to #00FF00",
			wantOn:     true, wantColor: &controller.RGB{G: 255},
		},
		{
			name:       "brightness_only",
			args:       map[string]any{"brightness": float64(10)},
			wantResult: "light set to 10% brightness",
			wantOn:     true, wantBright: f32(0.1),
		},
		{name: "turn_on", args: map[string]any{"on": true}, wantResult: "light turned on", wantOn: true},
		{name: "turn_off", args: map[string]any{"on": false}, wantResult: "light turned off"},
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

	for _, name := range []string{"on", "color", "brightness"} {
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
