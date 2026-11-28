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

func containsLower(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), substr)
}
