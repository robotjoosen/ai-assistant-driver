package speaker

import (
	"context"
	"errors"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type fakeController struct {
	action controller.SpeakerAction
	called bool
	err    error
}

func (f *fakeController) ControlSpeaker(action controller.SpeakerAction) error {
	f.action, f.called = action, true

	return f.err
}

func TestTool_Execute(t *testing.T) {
	tests := []struct {
		name       string
		args       map[string]any
		wantAction controller.SpeakerAction
		wantResult string
		wantErr    bool
	}{
		{"stop", map[string]any{"action": "stop"}, controller.SpeakerStop, "Speaker stopped.", false},
		{"mute", map[string]any{"action": "mute"}, controller.SpeakerMute, "Speaker muted.", false},
		{"unmute", map[string]any{"action": "unmute"}, controller.SpeakerUnmute, "Speaker unmuted.", false},
		{"case_insensitive", map[string]any{"action": "Mute"}, controller.SpeakerMute, "Speaker muted.", false},
		{"unknown_action", map[string]any{"action": "explode"}, "", "", true},
		{"pause_is_not_offered", map[string]any{"action": "pause"}, "", "", true},
		{"action_not_text", map[string]any{"action": float64(2)}, "", "", true},
		{"no_action", map[string]any{}, "", "", true},
		{"null_action", map[string]any{"action": nil}, "", "", true},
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

			if fake.action != tt.wantAction || result != tt.wantResult {
				t.Errorf("action = %q, result = %q, want %q, %q", fake.action, result, tt.wantAction, tt.wantResult)
			}
		})
	}
}

func TestTool_ReportsControllerError(t *testing.T) {
	wantErr := errors.New("no media player")

	_, err := NewTool(&fakeController{err: wantErr}).Execute(context.Background(), map[string]any{"action": "stop"})
	if !errors.Is(err, wantErr) {
		t.Errorf("Execute() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestTool_SchemaListsEveryAction(t *testing.T) {
	tool := NewTool(&fakeController{})

	props, ok := tool.Parameters()["properties"].(map[string]any)
	if !ok {
		t.Fatal("Parameters() has no properties")
	}

	action, ok := props["action"].(map[string]any)
	if !ok {
		t.Fatal("no action property")
	}

	enum, _ := action["enum"].([]any)
	if len(enum) != len(controller.SpeakerActions()) {
		t.Errorf("enum = %v, want every speaker action", enum)
	}

	if required, _ := tool.Parameters()["required"].([]any); len(required) != 1 || required[0] != "action" {
		t.Errorf("required = %v, want action", required)
	}

	if tool.Name() != "control_speaker" {
		t.Errorf("Name() = %q, want control_speaker", tool.Name())
	}
}

func TestTool_IsSpokenDirectly(t *testing.T) {
	direct, ok := NewTool(&fakeController{}).(llm.DirectReplier)
	if !ok || !direct.Direct() {
		t.Error("the result should be spoken directly")
	}
}
