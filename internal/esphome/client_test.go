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

func TestBuildLightRequest(t *testing.T) {
	on := buildLightRequest(LightPayload{
		Key: 9, On: true,
		HasBrightness: true, Brightness: 0.5,
		HasColor: true, Red: 1, Green: 0.5, Blue: 0,
	})

	if on.Key != 9 || !on.HasState || !on.State {
		t.Errorf("state = key %d has %v on %v, want key 9, on", on.Key, on.HasState, on.State)
	}

	if !on.HasBrightness || on.Brightness != 0.5 {
		t.Errorf("brightness = %v/%v, want 0.5", on.HasBrightness, on.Brightness)
	}

	if !on.HasRgb || on.Red != 1 || on.Green != 0.5 || on.Blue != 0 {
		t.Errorf("rgb = %v %v/%v/%v, want 1/0.5/0", on.HasRgb, on.Red, on.Green, on.Blue)
	}

	if !on.HasEffect || on.Effect != "None" {
		t.Errorf("effect = %v/%q, want None so a firmware pulse stops", on.HasEffect, on.Effect)
	}

	plainOn := buildLightRequest(LightPayload{Key: 9, On: true})
	if plainOn.HasBrightness || plainOn.HasRgb {
		t.Error("turning on without settings must leave brightness and colour alone")
	}

	off := buildLightRequest(LightPayload{Key: 9})
	if !off.HasState || off.State || off.HasEffect {
		t.Errorf("off = has %v state %v effect %v, want an explicit off and no effect", off.HasState, off.State, off.HasEffect)
	}
}
