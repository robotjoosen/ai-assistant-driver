package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

// connectTimeout bounds connecting to one server and listing its tools.
const connectTimeout = 30 * time.Second

// Server is a connected MCP server and its wrapped tools.
type Server struct {
	Config ServerConfig
	Tools  []llm.Tool
}

// Connect connects to every configured server, lists its tools and wraps them.
// A server that fails to connect or list is logged and skipped. closeAll ends
// all sessions and is always non-nil.
func Connect(ctx context.Context, cfgs []ServerConfig) (servers []Server, closeAll func()) {
	var sessions []*sdk.ClientSession

	closeAll = func() {
		for _, session := range sessions {
			if err := session.Close(); err != nil {
				slog.Warn("closing MCP session", "error", err)
			}
		}
	}

	client := sdk.NewClient(&sdk.Implementation{Name: "ai-assistant-driver"}, nil)

	for _, cfg := range cfgs {
		session, tools, err := connectOne(ctx, client, cfg)
		if err != nil {
			slog.Warn("skipping MCP server", "server", cfg.Name, "error", err)
			continue
		}

		sessions = append(sessions, session)
		servers = append(servers, Server{Config: cfg, Tools: tools})
		slog.Info("MCP server connected", "server", cfg.Name, "tool_count", len(tools), "voice", cfg.Voice)
	}

	return servers, closeAll
}

func connectOne(ctx context.Context, client *sdk.Client, cfg ServerConfig) (*sdk.ClientSession, []llm.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	session, err := client.Connect(ctx, newTransport(cfg), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connecting: %w", err)
	}

	tools, err := listTools(ctx, cfg.Name, session)
	if err != nil {
		if closeErr := session.Close(); closeErr != nil {
			slog.Warn("closing MCP session", "server", cfg.Name, "error", closeErr)
		}
		return nil, nil, err
	}

	return session, tools, nil
}

func newTransport(cfg ServerConfig) sdk.Transport {
	if cfg.URL != "" {
		return &sdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: http.DefaultClient}
	}

	cmd := exec.Command(cfg.Command, cfg.Args...)
	// The subprocess inherits our environment plus the configured entries.
	cmd.Env = os.Environ()
	for key, value := range cfg.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	return &sdk.CommandTransport{Command: cmd}
}
