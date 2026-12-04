// Package volume exposes the voice device's speaker volume to the model as tools.
package volume

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const maxLevel = 100

// Controller changes and reports the device's speaker volume.
type Controller interface {
	SetVolume(level float32) error
	IncreaseVolume() error
	DecreaseVolume() error
	Volume() (level float32, muted, known bool)
}

type setTool struct {
	controller Controller
}

type getTool struct {
	controller Controller
}

// NewTools returns the set_volume and get_volume tools. They are not in llm's global registry
// because they need the controller, which exists only once the device is wired up.
func NewTools(controller Controller) []llm.Tool {
	return []llm.Tool{&setTool{controller: controller}, &getTool{controller: controller}}
}

// Direct says the result is a sentence worth speaking as the reply.
func (t *getTool) Direct() bool {
	return true
}

func (t *getTool) Name() string {
	return "get_volume"
}

func (t *getTool) Description() string {
	return "Get the current speaker volume of the voice assistant device and whether it is muted."
}

func (t *getTool) Parameters() map[string]any {
	return map[string]any{}
}

func (t *getTool) Execute(_ context.Context, _ map[string]any) (string, error) {
	level, muted, known := t.controller.Volume()
	if !known {
		return "", errors.New("the device has not reported its volume yet")
	}

	state := "not muted"
	if muted {
		state = "muted"
	}

	return fmt.Sprintf("Volume is %d percent, %s.", int(math.Round(float64(level)*maxLevel)), state), nil
}

// Direct says the result is a sentence worth speaking as the reply.
func (t *setTool) Direct() bool {
	return true
}

func (t *setTool) Name() string {
	return "set_volume"
}

func (t *setTool) Description() string {
	return "Change the speaker volume of the voice assistant device. Give level (0 to 100 percent) " +
		"for an exact volume, or change (up or down) to nudge it one step. Give exactly one of them."
}

func (t *setTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"level": map[string]any{
				"type":        "integer",
				"description": "Exact volume in percent, 0 to 100",
			},
			"change": map[string]any{
				"type":        "string",
				"description": "Raise or lower the volume by one step",
				"enum":        []any{"up", "down"},
			},
		},
	}
}

func (t *setTool) Execute(_ context.Context, args map[string]any) (string, error) {
	// A JSON null means the model left the argument out.
	level, change := args["level"], args["change"]
	hasLevel, hasChange := level != nil, change != nil

	switch {
	case hasLevel == hasChange:
		return "", errors.New("give exactly one of level or change")
	case hasLevel:
		return t.setLevel(level)
	default:
		return t.nudge(change)
	}
}

func (t *setTool) setLevel(value any) (string, error) {
	percent, ok := value.(float64)
	if !ok || percent < 0 || percent > maxLevel {
		return "", fmt.Errorf("level must be a number from 0 to %d", maxLevel)
	}

	if err := t.controller.SetVolume(float32(percent / maxLevel)); err != nil {
		return "", fmt.Errorf("setting volume: %w", err)
	}

	return fmt.Sprintf("Volume set to %d percent.", int(percent)), nil
}

func (t *setTool) nudge(value any) (string, error) {
	direction, _ := value.(string)

	var err error

	switch strings.ToLower(direction) {
	case "up":
		err = t.controller.IncreaseVolume()
		direction = "up"
	case "down":
		err = t.controller.DecreaseVolume()
		direction = "down"
	default:
		return "", errors.New(`change must be "up" or "down"`)
	}

	if err != nil {
		return "", fmt.Errorf("changing volume: %w", err)
	}

	return "Volume turned " + direction + ".", nil
}
