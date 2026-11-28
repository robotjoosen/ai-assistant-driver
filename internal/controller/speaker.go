package controller

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
)

// ErrInvalidSpeakerAction is returned for an action ControlSpeaker does not know.
var ErrInvalidSpeakerAction = errors.New("invalid speaker action")

// SpeakerAction is something to do with the device's speaker.
type SpeakerAction string

// The speaker actions. Mute keeps the volume level. There is no pause: the device plays
// everything as an announcement, which ESPHome's speaker media player cannot pause. A pause
// command only makes it report paused instead of idle until a play command, so the daemon
// would never see playback end.
const (
	SpeakerStop   SpeakerAction = "stop"
	SpeakerMute   SpeakerAction = "mute"
	SpeakerUnmute SpeakerAction = "unmute"
)

var speakerActions = map[SpeakerAction]esphome.MediaPlayerAction{
	SpeakerStop:   esphome.MediaPlayerStop,
	SpeakerMute:   esphome.MediaPlayerMute,
	SpeakerUnmute: esphome.MediaPlayerUnmute,
}

// SpeakerActions lists the actions ControlSpeaker accepts.
func SpeakerActions() []SpeakerAction {
	return []SpeakerAction{SpeakerStop, SpeakerMute, SpeakerUnmute}
}

// ControlSpeaker stops, mutes or unmutes the device's speaker. It is safe to call from any
// goroutine.
func (c *Controller) ControlSpeaker(action SpeakerAction) error {
	deviceAction, ok := speakerActions[action]
	if !ok {
		return fmt.Errorf("%w: %q", ErrInvalidSpeakerAction, action)
	}

	slog.Info("controlling speaker", "action", action)

	err := c.sendMediaPlayerCommand(func(key uint32) esphome.Command {
		return esphome.Command{
			Type:    esphome.CommandMediaPlayerControl,
			Payload: esphome.MediaPlayerControlPayload{Key: key, Action: deviceAction},
		}
	})
	if err != nil {
		return err
	}

	if action == SpeakerStop {
		select {
		case c.speakerStops <- struct{}{}:
		default:
		}
	}

	return nil
}

// handleSpeakerStop cancels the rest of a chunked reply, which Run owns. Without it the next
// sentence would start playing right after the stop.
func (c *Controller) handleSpeakerStop() {
	if c.chunking() {
		slog.Info("speaker stopped, dropping the rest of the reply")
		c.endChunks()
	}
}
