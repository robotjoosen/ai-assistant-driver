package main

import (
	"context"
	"strings"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
	"github.com/robotjoosen/ai-assistant-driver/internal/tools/mcp"
)

type stubTool string

func (s stubTool) Name() string                                            { return string(s) }
func (s stubTool) Description() string                                     { return "" }
func (s stubTool) Parameters() map[string]any                              { return nil }
func (s stubTool) Execute(context.Context, map[string]any) (string, error) { return "", nil }

func names(tools []llm.Tool) []string {
	out := make([]string, len(tools))
	for i, tool := range tools {
		out[i] = tool.Name()
	}

	return out
}

func TestSplitMCPTools_VoiceOnlyGetsOptedInServers(t *testing.T) {
	native := []llm.Tool{stubTool("weather")}
	servers := []mcp.Server{
		{Config: mcp.ServerConfig{Name: "open", Voice: true}, Tools: []llm.Tool{stubTool("open_a")}},
		{Config: mcp.ServerConfig{Name: "closed"}, Tools: []llm.Tool{stubTool("closed_b")}},
	}

	voice, ssh := splitMCPTools(native, servers)

	if got := names(voice); len(got) != 2 || got[0] != "weather" || got[1] != "open_a" {
		t.Errorf("voice tools = %v, want [weather open_a]", got)
	}
	if got := names(ssh); len(got) != 3 || got[2] != "closed_b" {
		t.Errorf("ssh tools = %v, want native plus both servers", got)
	}
}

func TestRedactedURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"plain", "http://localhost:11434", "http://localhost:11434"},
		{"password_masked", "https://user:s3cret@host.example/v1", "https://user:xxxxx@host.example/v1"},
		{"unparseable", "http://[::1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redactedURL(tt.raw)
			if got != tt.want {
				t.Errorf("redactedURL() = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, "s3cret") {
				t.Errorf("redactedURL() leaks the password: %q", got)
			}
		})
	}
}
