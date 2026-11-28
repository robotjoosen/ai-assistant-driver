package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"

	"github.com/robotjoosen/ai-assistant-driver/internal/config"
	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/history"
	"github.com/robotjoosen/ai-assistant-driver/internal/http"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm/ollama"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
	"github.com/robotjoosen/ai-assistant-driver/internal/stt"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/mcp"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/openwrt"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/speedtest"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/weather"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

func loadConfiguration() (*config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.GetLogLevel(),
	}))

	slog.SetDefault(logger)

	return cfg, nil
}

func connectToESPHome(shutdownCtx context.Context, address string) (*esphome.Client, error) {
	slog.Info("connecting to ESPHome device", "address", address)

	client := esphome.NewClient(address)

	if err := client.ConnectWithRetry(shutdownCtx); err != nil {
		return nil, fmt.Errorf("failed to connect to ESPHome device: %w", err)
	}

	if err := client.SubscribeVoiceAssistant(shutdownCtx); err != nil {
		client.Close()
		return nil, fmt.Errorf("failed to subscribe to voice assistant: %w", err)
	}

	client.StartReconnectionHandler(shutdownCtx)

	slog.Info("connected to ESPHome device", "address", address)

	return client, nil
}

func newSTTTranscriber(ctx context.Context, cfg *config.Config) (stt.Transcriber, error) {
	if cfg.Conversational.Host == "" && cfg.Conversational.Port == 0 {
		return nil, fmt.Errorf("STT configuration is required. Please set STT_HOST and STT_PORT")
	}

	sttClient, err := stt.NewTranscriber(cfg.Conversational, cfg.VAD)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize STT: %w", err)
	}

	slog.Info("STT service initialized", "host", cfg.Conversational.Host, "port", cfg.Conversational.Port)

	return sttClient, nil
}

func newLLMClient(cfg *config.Config) (llm.Client, error) {
	client, err := ollama.NewClient(ollama.Config{
		URL:           cfg.LLM.BaseURL(),
		APIKey:        cfg.LLM.APIKey,
		Model:         cfg.LLM.Model,
		SystemMessage: cfg.LLM.SystemMessage,
		Think:         cfg.LLM.Think,
		KeepAlive:     cfg.LLM.KeepAlive,
	})
	if err != nil {
		return nil, fmt.Errorf("creating LLM client: %w", err)
	}

	slog.Info("LLM client initialized", "url", redactedURL(cfg.LLM.BaseURL()), "model", cfg.LLM.Model)

	return client, nil
}

// redactedURL returns raw with any password masked, or "" when it does not
// parse, so a malformed value carrying a credential is never logged.
func redactedURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	return parsed.Redacted()
}

// newHTTPServer builds the HTTP server without starting it. The controller is
// attached with SetController afterwards because it needs the server as its
// WAV server first.
func newHTTPServer(cfg *config.Config, ttsSynthesizer tts.Synthesizer) *http.Server {
	server := http.NewServer(cfg.Conversational.HTTPHost, cfg.Conversational.HTTPPort)
	server.SetTTSSynthesizer(ttsSynthesizer)
	server.SetAPIKey(cfg.API.APIKey)

	return server
}

func newTTSSynthesizer(ctx context.Context, cfg *config.Config) (tts.Synthesizer, error) {
	synthesizer, err := tts.NewSynthesizer(cfg.Conversational)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize TTS synthesizer: %w", err)
	}

	slog.Info("TTS synthesizer initialized", "tts_host", cfg.Conversational.SynthesizerHost, "tts_port", cfg.Conversational.SynthesizerPort)

	return synthesizer, nil
}

func newHistoryManager(cfg *config.Config, llmClient llm.Client) (*history.ConversationManager, error) {
	manager, err := history.NewConversationManager(cfg.Conversational.HistoryStoragePath, llmClient)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize history manager: %w", err)
	}

	slog.Info("history manager initialized", "storage_path", cfg.Conversational.HistoryStoragePath)

	return manager, nil
}

// newNativeTools registers the built-in tools once and returns them.
func newNativeTools(cfg *config.Config) []llm.Tool {
	openwrtClient := openwrt.NewClient(
		cfg.OpenWrt.Host,
		cfg.OpenWrt.Port,
		cfg.OpenWrt.Username,
		cfg.OpenWrt.Password,
	)
	openwrt.Register(openwrtClient)

	weatherClient := weather.NewClient(
		cfg.Weather.Latitude,
		cfg.Weather.Longitude,
	)
	weather.Register(weatherClient)

	speedtestClient := speedtest.NewClient()
	speedtest.Register(speedtestClient)

	tools := llm.GetTools()
	slog.Info("native tools registered", "tool_count", len(tools))

	return tools
}

// newThinkingPhase builds a thinking phase with its own tool executor, so each
// channel can get its own tool set.
func newThinkingPhase(llmClient llm.Client, historyManager *history.ConversationManager, tools []llm.Tool) *phases.ThinkingPhase {
	executor := llm.NewToolExecutor()
	executor.Register(tools...)

	return phases.NewThinkingPhase(llmClient, historyManager, executor)
}

// splitMCPTools returns the tool sets of the voice and SSH channels: the native
// tools plus MCP tools, where voice only gets tools of servers with Voice set.
func splitMCPTools(native []llm.Tool, servers []mcp.Server) (voice, ssh []llm.Tool) {
	voice = append(voice, native...)
	ssh = append(ssh, native...)

	for _, server := range servers {
		ssh = append(ssh, server.Tools...)
		if server.Config.Voice {
			voice = append(voice, server.Tools...)
		}
	}

	return voice, ssh
}
