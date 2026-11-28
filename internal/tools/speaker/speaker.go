// Package speaker exposes stop, pause, resume and mute for the voice device's speaker as a tool.
package speaker

import (
	"context"
	"fmt"
	"strings"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

// Controller controls the device's speaker.
type Controller interface {
	ControlSpeaker(action controller.SpeakerAction) error
}

type tool struct {
	controller Controller
}

// NewTool returns the control_speaker tool. It is not in llm's global registry because it needs
// the controller, which exists only once the device is wired up.
func NewTool(controller Controller) llm.Tool {
	return &tool{controller: controller}
}

// Direct says the result is a sentence worth speaking as the reply.
func (t *tool) Direct() bool {
	return true
}

func (t *tool) Name() string {
	return "control_speaker"
}

func (t *tool) Description() string {
	return "Control the speaker of the voice assistant device: stop what it is playing, or mute and " +
		"unmute the speaker. Muting keeps the volume level. Pausing is not possible."
}

func (t *tool) Parameters() map[string]any {
	actions := make([]any, 0, len(controller.SpeakerActions()))
	for _, action := range controller.SpeakerActions() {
		actions = append(actions, string(action))
	}

	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": "What to do with the speaker",
				"enum":        actions,
			},
		},
		"required": []any{"action"},
	}
}

var results = map[controller.SpeakerAction]string{
	controller.SpeakerStop:   "Speaker stopped.",
	controller.SpeakerMute:   "Speaker muted.",
	controller.SpeakerUnmute: "Speaker unmuted.",
}

func (t *tool) Execute(_ context.Context, args map[string]any) (string, error) {
	name, _ := args["action"].(string)
	action := controller.SpeakerAction(strings.ToLower(name))

	result, ok := results[action]
	if !ok {
		return "", fmt.Errorf("action must be one of %v", controller.SpeakerActions())
	}

	if err := t.controller.ControlSpeaker(action); err != nil {
		return "", fmt.Errorf("controlling speaker: %w", err)
	}

	return result, nil
}
