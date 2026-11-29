package config

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestLoad_Success(t *testing.T) {
	os.Setenv("ESP_HOME_ADDRESS", "192.168.1.100:6053")
	os.Setenv("LOG_LEVEL", "debug")
	os.Setenv("LLM_MODEL", "llama3.2")
	defer os.Unsetenv("ESP_HOME_ADDRESS")
	defer os.Unsetenv("LOG_LEVEL")
	defer os.Unsetenv("LLM_MODEL")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.ESPHomeAddress != "192.168.1.100:6053" {
		t.Errorf("expected address 192.168.1.100:6053, got %s", cfg.ESPHomeAddress)
	}

	if cfg.LogLevel != "debug" {
		t.Errorf("expected log level debug, got %s", cfg.LogLevel)
	}

	if cfg.LLM.Model != "llama3.2" {
		t.Errorf("expected LLM model llama3.2, got %s", cfg.LLM.Model)
	}
}

func TestLoad_DefaultLogLevel(t *testing.T) {
	os.Setenv("ESP_HOME_ADDRESS", "192.168.1.100:6053")
	os.Setenv("LLM_MODEL", "llama3.2")
	defer os.Unsetenv("ESP_HOME_ADDRESS")
	defer os.Unsetenv("LLM_MODEL")
	os.Unsetenv("LOG_LEVEL")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.LogLevel != "info" {
		t.Errorf("expected default log level info, got %s", cfg.LogLevel)
	}
}

func TestLoad_MissingAddress(t *testing.T) {
	os.Unsetenv("ESP_HOME_ADDRESS")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for missing address, got nil")
	}

	if !errors.Is(err, ErrESPHomeAddressRequired) {
		t.Errorf("expected ErrESPHomeAddressRequired, got %v", err)
	}
}

func TestGetLogLevel(t *testing.T) {
	tests := []struct {
		level string
		want  int
	}{
		{"debug", -4},
		{"info", 0},
		{"warn", 4},
		{"error", 8},
		{"unknown", 0},
	}

	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			cfg := &Config{LogLevel: tt.level}
			got := cfg.GetLogLevel()
			if int(got) != tt.want {
				t.Errorf("got level %d, want %d", got, tt.want)
			}
		})
	}
}

func TestErrors(t *testing.T) {
	if ErrESPHomeAddressRequired.Error() != "ESP_HOME_ADDRESS or ESP_HOME_NAME is required" {
		t.Error("ErrESPHomeAddressRequired message mismatch")
	}
}

func TestLLMConfig_BaseURL(t *testing.T) {
	tests := []struct {
		name string
		cfg  LLMConfig
		want string
	}{
		{"url_wins", LLMConfig{URL: "http://other:1234", Host: "localhost", Port: 11434}, "http://other:1234"},
		{"builds_from_host_and_port", LLMConfig{Host: "localhost", Port: 11434}, "http://localhost:11434"},
		{"cloud_url_kept_as_is", LLMConfig{URL: "https://ollama.com"}, "https://ollama.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.BaseURL(); got != tt.want {
				t.Errorf("BaseURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoad_AgentTimeouts(t *testing.T) {
	t.Setenv("ESP_HOME_ADDRESS", "192.168.1.100:6053")
	t.Setenv("LLM_MODEL", "llama3.2")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.VoiceReplyTimeout != 3*time.Minute || cfg.Agent.MessageTimeout != 2*time.Minute {
		t.Errorf("default timeouts = %v / %v, want 3m / 2m", cfg.Agent.VoiceReplyTimeout, cfg.Agent.MessageTimeout)
	}

	t.Setenv("VOICE_REPLY_TIMEOUT", "30s")
	t.Setenv("AGENT_MESSAGE_TIMEOUT", "45s")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.VoiceReplyTimeout != 30*time.Second || cfg.Agent.MessageTimeout != 45*time.Second {
		t.Errorf("timeouts = %v / %v, want 30s / 45s", cfg.Agent.VoiceReplyTimeout, cfg.Agent.MessageTimeout)
	}
}

func TestLoad_SpeakQueueTimeout(t *testing.T) {
	t.Setenv("ESP_HOME_ADDRESS", "192.168.1.100:6053")
	t.Setenv("LLM_MODEL", "llama3.2")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.SpeakQueueTimeout != 30*time.Second {
		t.Errorf("default SpeakQueueTimeout = %v, want 30s", cfg.Agent.SpeakQueueTimeout)
	}

	t.Setenv("SPEAK_QUEUE_TIMEOUT", "5s")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.SpeakQueueTimeout != 5*time.Second {
		t.Errorf("SpeakQueueTimeout = %v, want 5s", cfg.Agent.SpeakQueueTimeout)
	}
}

func TestLoad_VoicePlaybackTimeout(t *testing.T) {
	t.Setenv("ESP_HOME_ADDRESS", "192.168.1.100:6053")
	t.Setenv("LLM_MODEL", "llama3.2")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.VoicePlaybackTimeout != 30*time.Second {
		t.Errorf("default VoicePlaybackTimeout = %v, want 30s", cfg.Agent.VoicePlaybackTimeout)
	}

	t.Setenv("VOICE_PLAYBACK_TIMEOUT", "45s")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.VoicePlaybackTimeout != 45*time.Second {
		t.Errorf("VoicePlaybackTimeout = %v, want 45s", cfg.Agent.VoicePlaybackTimeout)
	}
}
