package wyoming

import "encoding/json"

type EventType string

const (
	EventAudioStart        EventType = "audio-start"
	EventAudioChunk        EventType = "audio-chunk"
	EventAudioStop         EventType = "audio-stop"
	EventTranscript        EventType = "transcript"
	EventInfo              EventType = "info"
	EventVersion           EventType = "version"
	EventTranscribe        EventType = "transcribe"
	EventSynthesize        EventType = "synthesize"
	EventSynthesizeStopped EventType = "synthesize-stopped"
)

type Event struct {
	Type          EventType      `json:"type"`
	Data          map[string]any `json:"data,omitempty"`
	PayloadLength int            `json:"payload_length,omitempty"`
}

type AudioStartData struct {
	Rate     int `json:"rate"`
	Width    int `json:"width"`
	Channels int `json:"channels"`
}

type TranscriptData struct {
	Text  string `json:"text"`
	Final bool   `json:"final"`
}

func (e *Event) GetAudioStartData() (*AudioStartData, error) {
	dataBytes, err := json.Marshal(e.Data)
	if err != nil {
		return nil, err
	}
	var audioData AudioStartData
	if err := json.Unmarshal(dataBytes, &audioData); err != nil {
		return nil, err
	}
	return &audioData, nil
}

func (e *Event) GetTranscriptData() (*TranscriptData, error) {
	dataBytes, err := json.Marshal(e.Data)
	if err != nil {
		return nil, err
	}
	var transcriptData TranscriptData
	if err := json.Unmarshal(dataBytes, &transcriptData); err != nil {
		return nil, err
	}
	return &transcriptData, nil
}

func NewAudioStartEvent(rate, width, channels int) *Event {
	return &Event{
		Type: EventAudioStart,
		Data: map[string]any{
			"rate":     rate,
			"width":    width,
			"channels": channels,
		},
	}
}

func NewAudioChunkEvent(rate, width, channels int, timestamp int, payloadLength int) *Event {
	return &Event{
		Type: EventAudioChunk,
		Data: map[string]any{
			"rate":      rate,
			"width":     width,
			"channels":  channels,
			"timestamp": timestamp,
		},
		PayloadLength: payloadLength,
	}
}

func NewAudioStopEvent(timestamp int) *Event {
	return &Event{
		Type: EventAudioStop,
		Data: map[string]any{
			"timestamp": timestamp,
		},
	}
}

func NewTranscribeEvent(language string) *Event {
	return &Event{
		Type: EventTranscribe,
		Data: map[string]any{
			"language": language,
		},
	}
}

func NewSynthesizeEvent(text string) *Event {
	return &Event{
		Type: EventSynthesize,
		Data: map[string]any{
			"text": text,
		},
	}
}
