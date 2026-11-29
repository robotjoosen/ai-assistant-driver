package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

var (
	ErrESPHomeAddressRequired = errors.New("ESP_HOME_ADDRESS or ESP_HOME_NAME is required")
	ErrLLMModelRequired       = errors.New("LLM_MODEL is required")
)

type Config struct {
	ESPHomeAddress string `env:"ESP_HOME_ADDRESS"`
	// ESPHomeName is the device's node name. When set, the daemon finds the device over mDNS
	// and follows it when its address changes; ESPHomeAddress is then only the first guess.
	ESPHomeName string `env:"ESP_HOME_NAME"`
	LogLevel    string `env:"LOG_LEVEL"`
	// MCPServers is a JSON array of MCP server definitions, parsed by mcp.ParseServers.
	MCPServers     string `env:"MCP_SERVERS"`
	Conversational ConversationalConfig
	VAD            VadConfig
	LLM            LLMConfig
	OpenWrt        OpenWrtConfig
	Weather        WeatherConfig
	API            APIConfig
	Agent          AgentConfig
	Chat           ChatConfig
}

// ChatConfig configures the SSH chat channel.
type ChatConfig struct {
	// SocketPath is the unix socket the chat client connects to; empty means
	// the chat package's default path.
	SocketPath string `env:"CHAT_SOCKET_PATH"`
}

// AgentConfig holds the timeouts of the voice-to-agent round trip.
type AgentConfig struct {
	// VoiceReplyTimeout is how long the voice channel waits for the agent's reply.
	VoiceReplyTimeout time.Duration `env:"VOICE_REPLY_TIMEOUT"`
	// VoicePlaybackTimeout is how long the voice session waits for the media player to
	// report idle before ending it anyway.
	VoicePlaybackTimeout time.Duration `env:"VOICE_PLAYBACK_TIMEOUT"`
	// SpeakQueueTimeout is how long a chat reply waits to be spoken on a busy device
	// before it is dropped.
	SpeakQueueTimeout time.Duration `env:"SPEAK_QUEUE_TIMEOUT"`
	// MessageTimeout bounds the agent's handling of one message.
	MessageTimeout time.Duration `env:"AGENT_MESSAGE_TIMEOUT"`
}

type ConversationalConfig struct {
	Host               string `env:"STT_HOST"`
	Port               int    `env:"STT_PORT"`
	Language           string `env:"STT_LANGUAGE"`
	StoragePath        string `env:"TTS_STORAGE_PATH"`
	HistoryStoragePath string `env:"HISTORY_STORAGE_PATH"`

	SynthesizerHost     string `env:"TTS_HOST"`
	SynthesizerPort     int    `env:"TTS_PORT"`
	SynthesizerLanguage string `env:"TTS_LANGUAGE"`

	HTTPHost string `env:"TTS_HTTP_HOST"`
	HTTPPort int    `env:"TTS_HTTP_PORT"`

	// TTSChunked is experimental: it speaks a voice reply sentence by sentence, so the
	// first sentence plays while the rest is still being synthesized.
	TTSChunked bool `env:"TTS_CHUNKED"`
}

type VadConfig struct {
	ThresholdRatio float64 `env:"VAD_THRESHOLD_RATIO"`
	MinSilenceMs   int     `env:"VAD_MIN_SILENCE_MS"`
}

type LLMConfig struct {
	URL           string `env:"LLM_URL"`
	APIKey        string `env:"LLM_API_KEY"`
	Host          string `env:"LLM_HOST"`
	Port          int    `env:"LLM_PORT"`
	Model         string `env:"LLM_MODEL"`
	SystemMessage string `env:"LLM_SYSTEM_MESSAGE"`
	// Think turns a reasoning model's thinking on or off; unset leaves it to the model.
	Think *bool `env:"LLM_THINK"`
	// KeepAlive is how long the server keeps the model loaded; zero uses its default.
	KeepAlive time.Duration `env:"LLM_KEEP_ALIVE"`
}

type OpenWrtConfig struct {
	Host     string `env:"OPENWRT_HOST"`
	Port     int    `env:"OPENWRT_PORT"`
	Username string `env:"OPENWRT_USERNAME"`
	Password string `env:"OPENWRT_PASSWORD"`
}

type WeatherConfig struct {
	Latitude  float64 `env:"WEATHER_LATITUDE"`
	Longitude float64 `env:"WEATHER_LONGITUDE"`
}

type APIConfig struct {
	Enabled bool   `env:"API_ENABLED"`
	APIKey  string `env:"API_KEY"`
}

func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Debug("error loading .env file", "error", err)
		}
	}

	cfg := &Config{
		LogLevel: "info",
		Conversational: ConversationalConfig{
			Host:                "localhost",
			Port:                10300,
			Language:            "en",
			StoragePath:         "data/tts",
			HistoryStoragePath:  "data/history",
			SynthesizerHost:     "localhost",
			SynthesizerPort:     10200,
			SynthesizerLanguage: "en",
			HTTPHost:            "0.0.0.0",
			HTTPPort:            8080,
		},
		VAD: VadConfig{
			ThresholdRatio: 2.5,
			MinSilenceMs:   1000,
		},
		LLM: LLMConfig{
			Host: "localhost",
			Port: 11434,
		},
		OpenWrt: OpenWrtConfig{
			Port:     80,
			Username: "root",
			Password: "password",
		},
		Weather: WeatherConfig{
			Latitude:  0,
			Longitude: 0,
		},
		API: APIConfig{
			Enabled: true,
		},
		Agent: AgentConfig{
			VoiceReplyTimeout:    3 * time.Minute,
			VoicePlaybackTimeout: 30 * time.Second,
			SpeakQueueTimeout:    30 * time.Second,
			MessageTimeout:       2 * time.Minute,
		},
	}

	if err := env.Parse(cfg); err != nil {
		return nil, err
	}

	if cfg.ESPHomeAddress == "" && cfg.ESPHomeName == "" {
		return nil, ErrESPHomeAddressRequired
	}

	if cfg.LLM.Model == "" {
		return nil, ErrLLMModelRequired
	}

	return cfg, nil
}

func (c *Config) GetLogLevel() slog.Level {
	switch c.LogLevel {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// BaseURL returns URL when set, else http://Host:Port.
func (c LLMConfig) BaseURL() string {
	if c.URL != "" {
		return c.URL
	}

	return fmt.Sprintf("http://%s:%d", c.Host, c.Port)
}
