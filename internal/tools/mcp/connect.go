package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const connectTimeout = 30 * time.Second

// Server is a connected MCP server and its wrapped tools.
type Server struct {
	Config ServerConfig
	Tools  []llm.Tool
}

// Connect connects to every configured server and wraps its tools, skipping servers that
// fail. closeAll ends all sessions and is always non-nil.
func Connect(ctx context.Context, cfgs []ServerConfig) (servers []Server, closeAll func()) {
	var sessions []openSession

	closeAll = func() {
		for _, open := range sessions {
			closeSession(open.config, open.session)
		}
	}

	client := sdk.NewClient(&sdk.Implementation{Name: "ai-assistant-driver"}, nil)

	for _, cfg := range cfgs {
		session, tools, err := connectOne(ctx, client, cfg)
		if err != nil {
			slog.Warn("skipping MCP server", "server", cfg.Name, "transport", transportName(cfg), "error", redact(cfg, err))
			continue
		}

		sessions = append(sessions, openSession{config: cfg, session: session})
		servers = append(servers, Server{Config: cfg, Tools: tools})
		slog.Info("MCP server connected", "server", cfg.Name, "tool_count", len(tools), "voice", cfg.Voice)
	}

	return servers, closeAll
}

type openSession struct {
	config  ServerConfig
	session *sdk.ClientSession
}

func closeSession(cfg ServerConfig, session *sdk.ClientSession) {
	if err := session.Close(); err != nil {
		slog.Warn("closing MCP session", "server", cfg.Name, "error", redact(cfg, err))
	}
}

func connectOne(ctx context.Context, client *sdk.Client, cfg ServerConfig) (*sdk.ClientSession, []llm.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	session, err := client.Connect(ctx, newTransport(cfg), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connecting: %w", err)
	}

	tools, err := listTools(ctx, cfg, session)
	if err != nil {
		closeSession(cfg, session)
		return nil, nil, err
	}

	return session, tools, nil
}

func newTransport(cfg ServerConfig) sdk.Transport {
	if cfg.URL != "" {
		return &sdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: http.DefaultClient}
	}

	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = buildEnv(cfg, os.Environ())

	return &sdk.CommandTransport{Command: cmd}
}

// inheritedEnv is all a stdio server takes from the daemon's environment; other secrets
// reach a server only through ServerConfig.Env.
var inheritedEnv = map[string]bool{
	"PATH": true, "HOME": true, "LANG": true, "LC_ALL": true, "TMPDIR": true,
	"USER": true, "LOGNAME": true, "SHELL": true, "TERM": true,
}

func buildEnv(cfg ServerConfig, parent []string) []string {
	var env []string
	for _, entry := range parent {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := cfg.Env[key]; inheritedEnv[key] && !overridden {
			env = append(env, entry)
		}
	}
	for key, value := range cfg.Env {
		env = append(env, key+"="+value)
	}

	return env
}

func transportName(cfg ServerConfig) string {
	if cfg.URL != "" {
		return "http"
	}

	return "stdio"
}

// redact replaces the URL, command and arguments in err, since they may carry tokens and
// the SDK echoes them.
func redact(cfg ServerConfig, err error) string {
	text := err.Error()
	secrets := append([]string{cfg.URL, cfg.Command}, cfg.Args...)
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "<redacted>")
		}
	}

	return text
}
