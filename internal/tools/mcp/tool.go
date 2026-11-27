package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

// tool wraps one MCP server tool as an llm.Tool.
type tool struct {
	name        string
	remoteName  string
	description string
	parameters  map[string]any
	session     *sdk.ClientSession
	config      ServerConfig
}

func (t *tool) Name() string               { return t.name }
func (t *tool) Description() string        { return t.description }
func (t *tool) Parameters() map[string]any { return t.parameters }

// Execute calls the remote tool and joins its text content. The call ends with
// ctx, so the caller's per-message timeout also bounds a hanging server.
func (t *tool) Execute(ctx context.Context, args map[string]any) (string, error) {
	result, err := t.session.CallTool(ctx, &sdk.CallToolParams{Name: t.remoteName, Arguments: args})
	if err != nil {
		// A plain error: wrapping err would keep the URL reachable through Unwrap.
		// A finished context is the caller's own and safe to wrap.
		if ctx.Err() != nil {
			return "", fmt.Errorf("calling MCP tool %s: %w", t.name, ctx.Err())
		}

		return "", fmt.Errorf("calling MCP tool %s: %s", t.name, redact(t.config, err))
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

// listTools lists the session's tools and wraps each one, prefixed with the server name.
func listTools(ctx context.Context, cfg ServerConfig, session *sdk.ClientSession) ([]llm.Tool, error) {
	var tools []llm.Tool

	for remote, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("listing tools: %w", err)
		}

		// The schema arrives as an arbitrary value; a JSON round trip gives a plain map.
		var parameters map[string]any
		encoded, err := json.Marshal(remote.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("encoding schema of %s: %w", remote.Name, err)
		}
		if err := json.Unmarshal(encoded, &parameters); err != nil {
			return nil, fmt.Errorf("decoding schema of %s: %w", remote.Name, err)
		}

		tools = append(tools, &tool{
			name:        cfg.Name + "_" + remote.Name,
			config:      cfg,
			remoteName:  remote.Name,
			description: remote.Description,
			parameters:  parameters,
			session:     session,
		})
	}

	return tools, nil
}
