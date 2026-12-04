package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type tool struct {
	name        string
	remoteName  string
	description string
	parameters  map[string]any
	conn        *connection
}

func (t *tool) Name() string               { return t.name }
func (t *tool) Description() string        { return t.description }
func (t *tool) Parameters() map[string]any { return t.parameters }

// Execute calls the remote tool and joins its text content. The call ends with
// ctx, so the caller's per-message timeout also bounds a hanging server.
func (t *tool) Execute(ctx context.Context, args map[string]any) (string, error) {
	params := &sdk.CallToolParams{Name: t.remoteName, Arguments: args}

	session := t.conn.current()
	result, err := session.CallTool(ctx, params)
	switch {
	case ctx.Err() != nil:
	case closedBeforeCall(err):
		// The call never reached the server, so retrying cannot run the tool twice.
		slog.Warn("MCP server connection lost, reconnecting", "server", t.conn.config.Name)

		if session, err = t.conn.reconnect(ctx, session); err == nil {
			result, err = session.CallTool(ctx, params)
		}
	case errors.Is(err, io.EOF):
		// The server stopped during the call and may have run the tool: reconnect for the next
		// call, but do not retry this one.
		slog.Warn("MCP server stopped during a call, reconnecting", "server", t.conn.config.Name)

		if _, reconnectErr := t.conn.reconnect(ctx, session); reconnectErr != nil {
			slog.Warn("MCP server reconnect failed", "server", t.conn.config.Name,
				"error", redact(t.conn.config, reconnectErr))
		}

		return "", fmt.Errorf("calling MCP tool %s: the server stopped during the call, "+
			"so it may or may not have run", t.name)
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("calling MCP tool %s: %w", t.name, ctx.Err())
		}

		// Not %w: wrapping err would keep the URL reachable through Unwrap.
		return "", fmt.Errorf("calling MCP tool %s: %s", t.name, redact(t.conn.config, err))
	}

	var texts []string
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	joined := strings.Join(texts, "\n")

	if result.IsError {
		return "", errors.New(joined)
	}

	return joined, nil
}

// closedBeforeCall says the call was refused without reaching a server: the stdio connection was
// already closed, or an HTTP server no longer knows the session. A call in flight when a stdio
// server exits fails with io.EOF instead, and may have run.
func closedBeforeCall(err error) bool {
	return errors.Is(err, sdk.ErrConnectionClosed) || errors.Is(err, sdk.ErrSessionMissing)
}

func listTools(ctx context.Context, conn *connection) ([]llm.Tool, error) {
	var tools []llm.Tool

	for remote, err := range conn.session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("listing tools: %w", err)
		}

		var parameters map[string]any
		encoded, err := json.Marshal(remote.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("encoding schema of %s: %w", remote.Name, err)
		}
		if err := json.Unmarshal(encoded, &parameters); err != nil {
			return nil, fmt.Errorf("decoding schema of %s: %w", remote.Name, err)
		}

		tools = append(tools, &tool{
			name:        conn.config.Name + "_" + remote.Name,
			remoteName:  remote.Name,
			description: remote.Description,
			parameters:  parameters,
			conn:        conn,
		})
	}

	return tools, nil
}
