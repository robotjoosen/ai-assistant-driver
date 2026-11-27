package main

import (
	"context"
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
