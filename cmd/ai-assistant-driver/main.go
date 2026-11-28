package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/chat"
	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
	"github.com/robotjoosen/ai-assistant-driver/internal/shutdown"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/mcp"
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

	// Also before loadConfiguration: the chat client needs no ESPHome or LLM settings.
	if len(os.Args) > 1 && os.Args[1] == "chat" {
		if err := runChat(os.Args[2:]); err != nil {
			slog.Error("chat failed", "error", err)
			os.Exit(1)
		}

		return
	}

	cfg, err := loadConfiguration()
	if err != nil {
		slog.Error("setup failed", "error", err)
		return
	}

	// Fail fast on a malformed value, before any connection is made. The error
	// never carries the content, which may hold tokens.
	mcpConfigs, err := mcp.ParseServers(cfg.MCPServers)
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
			STT:                  sttClient,
			TTSSynthesizer:       ttsSynthesizer,
			WAVServer:            httpServer,
			Inbox:                inbox,
			ReplyTimeout:         cfg.Agent.VoiceReplyTimeout,
			PlaybackTimeout:      cfg.Agent.VoicePlaybackTimeout,
			AnnounceQueueTimeout: cfg.Agent.SpeakQueueTimeout,
			ChunkedTTS:           cfg.Conversational.TTSChunked,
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

	// SSH gets every MCP tool; voice only those of servers the owner opted in.
	nativeTools := newNativeTools(cfg)
	mcpServers, closeMCP := mcp.Connect(shutdownMgr.Context(), mcpConfigs)
	shutdownMgr.Add(closeMCP)
	voiceTools, sshTools := splitMCPTools(nativeTools, mcpServers)
	router := agent.NewRouter()
	router.Register(agent.ChannelVoice, ctrl)
	router.SetSpeaker(ctrl)

	chatSocketPath := cfg.Chat.SocketPath
	if chatSocketPath == "" {
		chatSocketPath = chat.DefaultSocketPath()
	}
	chatServer := chat.NewServer(chatSocketPath, inbox)
	router.Register(agent.ChannelSSH, chatServer)
	router.AddObserver(chatServer)

	assistant := agent.New(agent.Config{
		Inbox:  inbox,
		Outbox: router,
		Thinkers: map[agent.Channel]agent.Thinker{
			agent.ChannelVoice: newThinkingPhase(llmClient, historyManager, voiceTools),
			agent.ChannelSSH:   newThinkingPhase(llmClient, historyManager, sshTools),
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

	if err := chatServer.Start(shutdownMgr.Context()); err != nil {
		slog.Error("setup failed", "error", fmt.Errorf("failed to start chat server: %w", err))
		shutdownMgr.Cancel()
		<-shutdownMgr.Done()
		return
	}
	shutdownMgr.Add(func() {
		if err := chatServer.Close(); err != nil {
			slog.Warn("closing chat server", "error", err)
		}
	})

	slog.Info("listening for voice assistant events and audio")

	go ctrl.Run(shutdownMgr.Context())
	go assistant.Run(shutdownMgr.Context())

	<-shutdownMgr.Done()
}

const chatUsage = "usage: ai-assistant-driver chat [--speak]"

// parseChatFlags parses the arguments after "chat" and reports whether
// --speak was given. For -h/--help the error wraps flag.ErrHelp.
func parseChatFlags(args []string) (speak bool, err error) {
	flags := flag.NewFlagSet("chat", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&speak, "speak", false, "also speak replies on the device")

	if err := flags.Parse(args); err != nil {
		return false, fmt.Errorf("%w (%s)", err, chatUsage)
	}
	if flags.NArg() > 0 {
		return false, fmt.Errorf("unexpected argument %q (%s)", flags.Arg(0), chatUsage)
	}

	return speak, nil
}

// runChat runs the interactive chat client until stdin ends or the user interrupts.
func runChat(args []string) error {
	speak, err := parseChatFlags(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(chatUsage)

		return nil
	}
	if err != nil {
		return err
	}

	socketPath := os.Getenv(chat.EnvSocketPath)
	if socketPath == "" {
		socketPath = chat.DefaultSocketPath()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	return chat.RunClient(ctx, socketPath, os.Stdin, os.Stdout, speak)
}
