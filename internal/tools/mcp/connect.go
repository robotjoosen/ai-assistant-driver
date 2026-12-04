package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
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
	var connections []*connection

	closeAll = func() {
		for _, conn := range connections {
			conn.close()
		}
	}

	client := sdk.NewClient(&sdk.Implementation{Name: "ai-assistant-driver"}, nil)

	for _, cfg := range cfgs {
		conn, tools, err := connectOne(ctx, client, cfg)
		if err != nil {
			slog.Warn("skipping MCP server", "server", cfg.Name, "transport", transportName(cfg), "error", redact(cfg, err))
			continue
		}

		connections = append(connections, conn)
		servers = append(servers, Server{Config: cfg, Tools: tools})
		slog.Info("MCP server connected", "server", cfg.Name, "tool_count", len(tools), "voice", cfg.Voice)
	}

	return servers, closeAll
}

// connection is one server's session, shared by all of its tools. When the server goes away
// the next call replaces the session, so a crashed stdio server is started again.
type connection struct {
	config ServerConfig
	dial   func(ctx context.Context) (*sdk.ClientSession, error)

	mu      sync.Mutex
	session *sdk.ClientSession
}

func (c *connection) current() *sdk.ClientSession {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.session
}

// reconnect closes stale and dials a new session. Closing ends an HTTP session and stops a stdio
// server that is still running; the SDK has already reaped one that exited. When
// another tool of the same server already replaced stale, it returns that session instead.
func (c *connection) reconnect(ctx context.Context, stale *sdk.ClientSession) (*sdk.ClientSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.session != stale {
		return c.session, nil
	}

	closeSession(c.config, stale)

	session, err := c.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("reconnecting: %w", err)
	}

	c.session = session
	slog.Info("MCP server reconnected", "server", c.config.Name)

	return session, nil
}

func (c *connection) close() {
	closeSession(c.config, c.current())
}

func closeSession(cfg ServerConfig, session *sdk.ClientSession) {
	if err := session.Close(); err != nil {
		slog.Warn("closing MCP session", "server", cfg.Name, "error", redact(cfg, err))
	}
}

func connectOne(ctx context.Context, client *sdk.Client, cfg ServerConfig) (*connection, []llm.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	conn := &connection{config: cfg, dial: func(ctx context.Context) (*sdk.ClientSession, error) {
		ctx, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()

		return client.Connect(ctx, newTransport(cfg), nil)
	}}

	session, err := conn.dial(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("connecting: %w", err)
	}

	conn.session = session

	tools, err := listTools(ctx, conn)
	if err != nil {
		conn.close()
		return nil, nil, err
	}

	return conn, tools, nil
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
