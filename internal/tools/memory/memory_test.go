package memory

import (
	"context"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/history"
)

func newTools(t *testing.T) (remember, forget func(map[string]any) (string, error)) {
	t.Helper()

	store, err := history.NewConversationManager(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewConversationManager() error = %v", err)
	}

	tools := NewTools(store, "voice")

	return func(args map[string]any) (string, error) { return tools[0].Execute(context.Background(), args) },
		func(args map[string]any) (string, error) { return tools[1].Execute(context.Background(), args) }
}

func TestRemember(t *testing.T) {
	remember, _ := newTools(t)

	got, err := remember(map[string]any{"fact": "The user's name is Roald."})
	if err != nil || got != "Remembered as #1." {
		t.Errorf("remember = %q, %v", got, err)
	}

	for _, args := range []map[string]any{{}, {"fact": nil}, {"fact": float64(3)}, {"fact": " "}} {
		if _, err := remember(args); err == nil {
			t.Errorf("remember(%v) succeeded, want an error", args)
		}
	}
}

func TestForget(t *testing.T) {
	tests := []struct {
		name    string
		id      any
		wantErr bool
	}{
		{"number", float64(1), false},
		{"text", "1", false},
		{"text_with_hash", "#1", false},
		{"fraction", 1.5, true},
		{"not_a_number", "1abc", true},
		{"missing", nil, true},
		{"unknown_id", float64(9), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remember, forget := newTools(t)
			if _, err := remember(map[string]any{"fact": "Remember me."}); err != nil {
				t.Fatalf("remember error = %v", err)
			}

			got, err := forget(map[string]any{"id": tt.id})
			if (err != nil) != tt.wantErr {
				t.Fatalf("forget(%v) = %q, %v; wantErr %v", tt.id, got, err, tt.wantErr)
			}
			if !tt.wantErr && got != "Forgot #1: Remember me." {
				t.Errorf("forget(%v) = %q", tt.id, got)
			}
		})
	}
}
