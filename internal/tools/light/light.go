// Package light exposes the colours of the voice device's light to the model as a tool.
package light

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const (
	maxPercent   = 100
	hexColorSize = 6
)

// Controller changes the device's light for one phase.
type Controller interface {
	SetLight(phase controller.LightPhase, settings controller.LightSettings) error
}

type tool struct {
	controller Controller
}

// NewTool returns the set_light tool. It is not in llm's global registry because it needs the
// controller, which exists only once the device is wired up.
func NewTool(controller Controller) llm.Tool {
	return &tool{controller: controller}
}

// Direct says the result is a sentence worth speaking as the reply.
func (t *tool) Direct() bool {
	return true
}

func (t *tool) Name() string {
	return "set_light"
}

func (t *tool) Description() string {
	return "Set the colour of the voice assistant device's light for one phase: idle (the resting " +
		"colour, default), listening, thinking, or reply (while it speaks). The device keeps the " +
		"colour. Listening and thinking pulse, so their brightness is fixed."
}

func (t *tool) Parameters() map[string]any {
	phases := make([]any, 0, len(controller.LightPhases()))
	for _, phase := range controller.LightPhases() {
		phases = append(phases, string(phase))
	}

	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"phase": map[string]any{
				"type":        "string",
				"description": "Which phase to set, idle if left out",
				"enum":        phases,
			},
			"on": map[string]any{
				"type":        "boolean",
				"description": "true turns the light on, false turns it off. Setting a colour or brightness turns it on.",
			},
			"color": map[string]any{
				"type":        "string",
				"description": "Colour as a hex code like #FF8800",
			},
			"brightness": map[string]any{
				"type":        "integer",
				"description": "Brightness in percent, 0 to 100",
			},
		},
	}
}

func (t *tool) Execute(_ context.Context, args map[string]any) (string, error) {
	settings := controller.LightSettings{On: true}

	phase, err := parsePhase(args["phase"])
	if err != nil {
		return "", err
	}

	// A JSON null means the model left the argument out.
	on, colorArg, brightnessArg := args["on"], args["color"], args["brightness"]
	hasOn, hasColor, hasBrightness := on != nil, colorArg != nil, brightnessArg != nil

	if !hasOn && !hasColor && !hasBrightness {
		return "", errors.New("give on, color or brightness")
	}

	if hasOn {
		value, ok := on.(bool)
		if !ok {
			return "", errors.New("on must be true or false")
		}

		settings.On = value
	}

	if !settings.On && (hasColor || hasBrightness) {
		return "", errors.New("a light that is turned off has no colour or brightness")
	}

	if hasColor {
		rgb, err := parseColor(colorArg)
		if err != nil {
			return "", err
		}

		settings.Color = &rgb
	}

	if hasBrightness {
		value, ok := brightnessArg.(float64)
		if !ok || value < 0 || value > maxPercent {
			return "", fmt.Errorf("brightness must be a number from 0 to %d", maxPercent)
		}

		brightness := float32(value / maxPercent)
		settings.Brightness = &brightness
	}

	if err := t.controller.SetLight(phase, settings); err != nil {
		return "", fmt.Errorf("setting light: %w", err)
	}

	name := strings.ToUpper(string(phase)[:1]) + string(phase)[1:] + " light"

	switch {
	case !settings.On:
		return name + " turned off.", nil
	case hasColor || hasBrightness:
		return name + " set.", nil
	default:
		return name + " turned on.", nil
	}
}

// parsePhase reads the phase argument, idle when it is absent.
func parsePhase(value any) (controller.LightPhase, error) {
	if value == nil {
		return controller.LightIdle, nil
	}

	name, _ := value.(string)

	for _, phase := range controller.LightPhases() {
		if string(phase) == name {
			return phase, nil
		}
	}

	return "", fmt.Errorf("phase must be one of %v", controller.LightPhases())
}

// parseColor reads #RRGGBB, with or without the hash.
func parseColor(value any) (controller.RGB, error) {
	text, ok := value.(string)
	text = strings.TrimPrefix(text, "#")

	number, err := strconv.ParseUint(text, 16, 32)
	if !ok || len(text) != hexColorSize || err != nil {
		return controller.RGB{}, errors.New("color must be a hex code like #FF8800")
	}

	return controller.RGB{R: int(number >> 16 & 0xFF), G: int(number >> 8 & 0xFF), B: int(number & 0xFF)}, nil
}
