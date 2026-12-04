package volume

import (
	"context"
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type fakeController struct {
	reported float32
	muted    bool
	known    bool
	level    float32
	setCall  bool
	ups      int
	downs    int
	err      error
}

func (f *fakeController) SetVolume(level float32) error {
	f.level, f.setCall = level, true

	return f.err
}

func (f *fakeController) IncreaseVolume() error {
	f.ups++

	return f.err
}

func (f *fakeController) Volume() (float32, bool, bool) {
	return f.reported, f.muted, f.known
}

func (f *fakeController) DecreaseVolume() error {
	f.downs++

	return f.err
}

func TestTool_Execute(t *testing.T) {
	tests := []struct {
		name       string
		args       map[string]any
		wantErr    bool
		wantResult string
		check      func(t *testing.T, f *fakeController)
	}{
		{
			name:       "level_sets_fraction",
			args:       map[string]any{"level": float64(40)},
			wantResult: "Volume set to 40 percent.",
			check: func(t *testing.T, f *fakeController) {
				if !f.setCall || f.level != 0.4 {
					t.Errorf("SetVolume level = %v (called %v), want 0.4", f.level, f.setCall)
				}
			},
		},
		{name: "level_zero_is_valid", args: map[string]any{"level": float64(0)}, wantResult: "Volume set to 0 percent."},
		{name: "level_hundred_is_valid", args: map[string]any{"level": float64(100)}, wantResult: "Volume set to 100 percent."},
		{name: "level_above_range", args: map[string]any{"level": float64(101)}, wantErr: true},
		{name: "level_below_range", args: map[string]any{"level": float64(-1)}, wantErr: true},
		{name: "level_not_a_number", args: map[string]any{"level": "loud"}, wantErr: true},
		{
			name:       "up",
			args:       map[string]any{"change": "up"},
			wantResult: "Volume turned up.",
			check: func(t *testing.T, f *fakeController) {
				if f.ups != 1 || f.downs != 0 {
					t.Errorf("ups = %d, downs = %d, want 1 and 0", f.ups, f.downs)
				}
			},
		},
		{
			name:       "down_is_case_insensitive",
			args:       map[string]any{"change": "Down"},
			wantResult: "Volume turned down.",
			check: func(t *testing.T, f *fakeController) {
				if f.downs != 1 || f.ups != 0 {
					t.Errorf("ups = %d, downs = %d, want 0 and 1", f.ups, f.downs)
				}
			},
		},
		{name: "unknown_change", args: map[string]any{"change": "sideways"}, wantErr: true},
		{name: "both_arguments", args: map[string]any{"level": float64(10), "change": "up"}, wantErr: true},
		{name: "no_arguments", args: map[string]any{}, wantErr: true},
		{name: "null_level_with_change", args: map[string]any{"level": nil, "change": "up"}, wantResult: "Volume turned up."},
		{name: "null_change_with_level", args: map[string]any{"level": float64(30), "change": nil}, wantResult: "Volume set to 30 percent."},
		{name: "both_null", args: map[string]any{"level": nil, "change": nil}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeController{}

			result, err := toolNamed(t, fake, "set_volume").Execute(context.Background(), tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr {
				if fake.setCall || fake.ups+fake.downs != 0 {
					t.Errorf("a rejected call must not reach the controller: %+v", fake)
				}

				return
			}

			if result != tt.wantResult {
				t.Errorf("result = %q, want %q", result, tt.wantResult)
			}

			if tt.check != nil {
				tt.check(t, fake)
			}
		})
	}
}

func TestTool_ReportsControllerError(t *testing.T) {
	wantErr := errors.New("no media player")

	_, err := toolNamed(t, &fakeController{err: wantErr}, "set_volume").Execute(context.Background(), map[string]any{"change": "up"})
	if !errors.Is(err, wantErr) {
		t.Errorf("Execute() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestTool_SchemaOffersBothControls(t *testing.T) {
	tool := toolNamed(t, &fakeController{}, "set_volume")

	props, ok := tool.Parameters()["properties"].(map[string]any)
	if !ok {
		t.Fatal("Parameters() has no properties")
	}

	for _, name := range []string{"level", "change"} {
		if _, ok := props[name]; !ok {
			t.Errorf("property %q missing", name)
		}
	}

}

func toolNamed(t *testing.T, controller Controller, name string) llm.Tool {
	t.Helper()

	for _, tool := range NewTools(controller) {
		if tool.Name() == name {
			return tool
		}
	}

	t.Fatalf("no tool named %s", name)

	return nil
}

func TestGetVolume(t *testing.T) {
	tests := []struct {
		name       string
		controller *fakeController
		want       string
		wantErr    bool
	}{
		{"reports_percent", &fakeController{known: true, reported: 0.4}, "Volume is 40 percent, not muted.", false},
		{"rounds_to_whole_percent", &fakeController{known: true, reported: 0.3}, "Volume is 30 percent, not muted.", false},
		{"reports_mute", &fakeController{known: true, reported: 0.5, muted: true}, "Volume is 50 percent, muted.", false},
		{"unknown_before_first_state", &fakeController{}, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toolNamed(t, tt.controller, "get_volume").Execute(context.Background(), nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}

			if got != tt.want {
				t.Errorf("result = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTools_AreSpokenDirectly(t *testing.T) {
	for _, tool := range NewTools(&fakeController{}) {
		direct, ok := tool.(llm.DirectReplier)
		if !ok || !direct.Direct() {
			t.Errorf("%s should have its result spoken directly", tool.Name())
		}
	}
}
