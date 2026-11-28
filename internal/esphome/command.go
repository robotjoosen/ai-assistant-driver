package esphome

import "strings"

type CommandType int

const (
	CommandSTTStart CommandType = iota
	CommandSTTEnd
	CommandVADStart
	CommandVADEnd
	CommandTTSStart
	CommandTTSEnd
	CommandVoiceAssistantStart
	CommandVoiceAssistantEnd
	CommandVolumeUp
	CommandVolumeDown
	CommandVolumeSet
	CommandPlayMedia
	CommandLightSet
	CommandMediaPlayerControl
)

type Command struct {
	Type    CommandType
	Payload interface{}
}

type TTSEndPayload struct {
	Text     string
	AudioURL string
}

type STTEndPayload struct {
	Text string
}

type MediaPlayerCommandPayload struct {
	Key uint32
}

type VolumeSetPayload struct {
	Key   uint32
	Level float32
}

// PlayMediaPayload asks the media player with the given key to play URL as an announcement.
type PlayMediaPayload struct {
	Key uint32
	URL string
	// Enqueue adds URL to the end of the announcement playlist instead of replacing
	// what is playing.
	Enqueue bool
}

// MediaPlayerAction is a stop or mute command for the media player.
type MediaPlayerAction int

// The media player actions.
const (
	MediaPlayerStop MediaPlayerAction = iota
	MediaPlayerMute
	MediaPlayerUnmute
)

// MediaPlayerControlPayload applies Action to the media player with the given key.
type MediaPlayerControlPayload struct {
	Key    uint32
	Action MediaPlayerAction
}

// LightPayload sets the light with the given key. Without On it turns the light off and ignores
// the rest. Brightness and the colour channels are 0 to 1.
type LightPayload struct {
	Key           uint32
	On            bool
	HasBrightness bool
	Brightness    float32
	HasColor      bool
	Red           float32
	Green         float32
	Blue          float32
}

func containsLower(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), substr)
}
