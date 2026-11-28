package esphome

import (
	"testing"
)

func TestVoiceAssistantPhase_String(t *testing.T) {
	tests := []struct {
		phase VoiceAssistantPhase
		want  string
	}{
		{VoiceAssistantPhaseIdle, "idle"},
		{VoiceAssistantPhaseListening, "listening"},
		{VoiceAssistantPhaseThinking, "thinking"},
		{VoiceAssistantPhaseReply, "reply"},
		{VoiceAssistantPhaseError, "error"},
		{VoiceAssistantPhaseMuted, "muted"},
		{VoiceAssistantPhaseNotReady, "not_ready"},
		{VoiceAssistantPhaseStopped, "stopped"},
		{VoiceAssistantPhase(99), "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.phase.String(); got != tt.want {
				t.Errorf("VoiceAssistantPhase.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestVoiceAssistantEvent_Fields(t *testing.T) {
	event := VoiceAssistantEvent{
		Phase: VoiceAssistantPhaseListening,
		Error: "test error",
	}

	if event.Phase != VoiceAssistantPhaseListening {
		t.Errorf("expected phase listening, got %v", event.Phase)
	}

	if event.Error != "test error" {
		t.Errorf("expected error 'test error', got %s", event.Error)
	}
}

func TestBuildPlayMediaRequest(t *testing.T) {
	tests := []struct {
		name    string
		payload PlayMediaPayload
		wantErr bool
	}{
		{"valid", PlayMediaPayload{Key: 42, URL: "http://192.168.1.2:8080/a.wav"}, false},
		{"zero_key", PlayMediaPayload{Key: 0, URL: "http://192.168.1.2:8080/a.wav"}, true},
		{"empty_url", PlayMediaPayload{Key: 42, URL: ""}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildPlayMediaRequest(tt.payload)
			if (err != nil) != tt.wantErr {
				t.Fatalf("buildPlayMediaRequest() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if req != nil {
					t.Errorf("expected nil request on error, got %v", req)
				}
				return
			}
			if req.Key != tt.payload.Key {
				t.Errorf("Key = %d, want %d", req.Key, tt.payload.Key)
			}
			if !req.HasMediaUrl || req.MediaUrl != tt.payload.URL {
				t.Errorf("media url = %v/%q, want %q", req.HasMediaUrl, req.MediaUrl, tt.payload.URL)
			}
			if !req.HasAnnouncement || !req.Announcement {
				t.Errorf("announcement flags = %v/%v, want both true", req.HasAnnouncement, req.Announcement)
			}
		})
	}
}

func TestBuildPlayMediaRequest_Enqueue(t *testing.T) {
	plain, err := buildPlayMediaRequest(PlayMediaPayload{Key: 42, URL: "http://h/a.wav"})
	if err != nil {
		t.Fatalf("buildPlayMediaRequest() error = %v", err)
	}

	if plain.HasCommand {
		t.Error("a plain play must not carry a command")
	}

	queued, err := buildPlayMediaRequest(PlayMediaPayload{Key: 42, URL: "http://h/a.wav", Enqueue: true})
	if err != nil {
		t.Fatalf("buildPlayMediaRequest() error = %v", err)
	}

	if !queued.HasCommand || queued.Command != mediaPlayerCommandEnqueue {
		t.Errorf("command = %v/%v, want enqueue", queued.HasCommand, queued.Command)
	}

	if !queued.HasMediaUrl || !queued.Announcement {
		t.Error("an enqueued play must still carry the URL and the announcement flag")
	}
}
