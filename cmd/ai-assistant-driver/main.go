package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/shutdown"
)

// version is set at build time via -ldflags "-X main.version=vX.Y.Z" (see
// .github/workflows/release.yml). It stays "dev" for unstamped local builds.
var version = "dev"

// inboxSize is how many messages can queue for the agent before senders see ErrInboxFull.
const inboxSize = 16

func main() {
	// Must be checked before loadConfiguration: --version has to work even
	// when required environment variables are missing, and must never start
	// the server or connect to ESPHome.
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(version)
		return
	}

	cfg, err := loadConfiguration()
	if err != nil {
		slog.Error("setup failed", "error", err)
		return
	}

	slog.Info("starting AI Assistant Driver", "address", cfg.ESPHomeAddress)

	shutdownMgr := shutdown.New()

	esphomeClient, err := connectToESPHome(shutdownMgr.Context(), cfg.ESPHomeAddress)
	if err != nil {
		slog.Error("setup failed", "error", err)
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}
	shutdownMgr.Add(func() { esphomeClient.Close() })

	sttClient, err := newSTTTranscriber(shutdownMgr.Context(), cfg)
	if err != nil {
		slog.Error("setup failed", "error", err)
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}
	shutdownMgr.Add(func() { sttClient.Close() })

	llmClient, err := newLLMClient(cfg)
	if err != nil {
		slog.Error("setup failed", "error", err)
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}

	ttsSynthesizer, err := newTTSSynthesizer(shutdownMgr.Context(), cfg)
	if err != nil {
		slog.Error("setup failed", "error", err)
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}

	historyManager, err := newHistoryManager(cfg, llmClient)
	if err != nil {
		slog.Error("setup failed", "error", err)
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}

	httpServer := newHTTPServer(cfg, ttsSynthesizer)

	inbox := agent.NewChannelInbox(inboxSize)

	ctrl := controller.New(
		controller.Config{
			STT:            sttClient,
			TTSSynthesizer: ttsSynthesizer,
			WAVServer:      httpServer,
			Inbox:          inbox,
			ReplyTimeout:   cfg.Agent.VoiceReplyTimeout,
			Conversational: controller.ConversationalConfig{
				StoragePath: cfg.Conversational.StoragePath,
			},
		},
		esphomeClient.Events(),
		esphomeClient.AudioEvents(),
		esphomeClient.MediaPlayerEvents(),
		esphomeClient.Commands(),
		esphomeClient.MediaPlayerKey,
	)

	httpServer.SetController(ctrl)

	// Both channels get the native tools for now; they can diverge per channel later.
	nativeTools := newNativeTools(cfg)
	router := agent.NewRouter()
	router.Register(agent.ChannelVoice, ctrl)

	assistant := agent.New(agent.Config{
		Inbox:  inbox,
		Outbox: router,
		Thinkers: map[agent.Channel]agent.Thinker{
			agent.ChannelVoice: newThinkingPhase(llmClient, historyManager, nativeTools),
			agent.ChannelSSH:   newThinkingPhase(llmClient, historyManager, nativeTools),
		},
		Hints: map[agent.Channel]string{
			agent.ChannelVoice: agent.VoiceHint,
			agent.ChannelSSH:   agent.SSHHint,
		},
		Recorder:       historyManager,
		MessageTimeout: cfg.Agent.MessageTimeout,
	})

	if err := httpServer.Start(); err != nil {
		slog.Error("setup failed", "error", fmt.Errorf("failed to start HTTP server: %w", err))
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}
	shutdownMgr.Add(func() { httpServer.Close() })

	slog.Info("HTTP server started", "url", httpServer.URL())

	slog.Info("listening for voice assistant events and audio")

	go ctrl.Run(shutdownMgr.Context())
	go assistant.Run(shutdownMgr.Context())

	<-shutdownMgr.Done()
}
