// Package memory exposes the remember and forget tools, which keep facts across conversations.
package memory

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/robotjoosen/ai-assistant-driver/internal/history"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

// Store keeps the remembered facts.
type Store interface {
	Remember(origin, text string) (history.Fact, error)
	Forget(id int) (history.Fact, error)
}

// NewTools returns the remember and forget tools. Origin is the channel the tools are given to
// ("voice" or "ssh"); it labels each fact so the model can tell spoken facts from typed ones.
func NewTools(store Store, origin string) []llm.Tool {
	return []llm.Tool{
		&rememberTool{store: store, origin: origin},
		&forgetTool{store: store},
	}
}

type rememberTool struct {
	store  Store
	origin string
}

func (t *rememberTool) Name() string {
	return "remember"
}

func (t *rememberTool) Description() string {
	return "Save a fact to keep across conversations, such as the user's name, a preference or " +
		"something they ask you to remember. Saved facts are shown to you in every later " +
		"conversation until forgotten. Write the fact as one short, self-contained sentence."
}

func (t *rememberTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"fact": map[string]any{
				"type":        "string",
				"description": "The fact to remember, as one short sentence",
			},
		},
		"required": []any{"fact"},
	}
}

func (t *rememberTool) Execute(_ context.Context, args map[string]any) (string, error) {
	text, _ := args["fact"].(string)

	fact, err := t.store.Remember(t.origin, text)
	if err != nil {
		return "", fmt.Errorf("remembering: %w", err)
	}

	return fmt.Sprintf("Remembered as #%d.", fact.ID), nil
}

type forgetTool struct {
	store Store
}

func (t *forgetTool) Name() string {
	return "forget"
}

func (t *forgetTool) Description() string {
	return "Remove a remembered fact by its id (the number after # in the remembered facts). " +
		"Use it when the user asks you to forget something or a fact is no longer true."
}

func (t *forgetTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type":        "integer",
				"description": "The id of the fact to forget",
			},
		},
		"required": []any{"id"},
	}
}

func (t *forgetTool) Execute(_ context.Context, args map[string]any) (string, error) {
	id, ok := factID(args["id"])
	if !ok {
		return "", fmt.Errorf("id must be a whole number")
	}

	fact, err := t.store.Forget(id)
	if err != nil {
		return "", fmt.Errorf("forgetting #%d: %w", id, err)
	}

	return fmt.Sprintf("Forgot #%d: %s", fact.ID, fact.Text), nil
}

// factID accepts the id as a JSON number or as text, since models send either.
func factID(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, false
		}
		return int(v), true
	case string:
		id, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(v), "#"))
		return id, err == nil
	}

	return 0, false
}
