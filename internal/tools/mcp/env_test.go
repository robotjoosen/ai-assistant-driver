package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBuildEnv(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin",
		"HOME=/home/u",
		"LANG=en_US.UTF-8",
		"MCP_SERVERS=[{\"env\":{\"TOKEN\":\"x\"}}]",
		"LLM_API_KEY=secret",
		"API_KEY=secret",
		"OPENWRT_PASSWORD=secret",
	}
	cfg := ServerConfig{Env: map[string]string{"TOKEN": "own", "HOME": "/override"}}

	got := map[string]string{}
	for _, entry := range buildEnv(cfg, parent) {
		key, value, _ := strings.Cut(entry, "=")
		got[key] = value
	}

	for _, key := range []string{"MCP_SERVERS", "LLM_API_KEY", "API_KEY", "OPENWRT_PASSWORD"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s leaked into the child environment", key)
		}
	}
	want := map[string]string{"PATH": "/usr/bin", "LANG": "en_US.UTF-8", "TOKEN": "own", "HOME": "/override"}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
}

const helperEnvVar = "MCP_TEST_HELPER_SERVER"

// TestHelperServer is not a test: Connect re-executes the test binary with it
// to get a real stdio MCP server whose tool reports the MCP_SERVERS variable.
func TestHelperServer(t *testing.T) {
	if os.Getenv(helperEnvVar) != "1" {
		t.Skip("only runs as a child process")
	}

	server := sdk.NewServer(&sdk.Implementation{Name: "helper", Version: "v0"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "env", Description: "reports MCP_SERVERS"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: "MCP_SERVERS=" + os.Getenv("MCP_SERVERS")},
			}}, nil, nil
		})

	if err := server.Run(context.Background(), &sdk.StdioTransport{}); err != nil {
		t.Fatalf("helper server: %v", err)
	}
}

func TestConnect_StdioChildDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("MCP_SERVERS", "leaky-secret")

	servers, closeAll := Connect(context.Background(), []ServerConfig{{
		Name:    "helper",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperServer$"},
		Env:     map[string]string{helperEnvVar: "1"},
	}})
	defer closeAll()

	if len(servers) != 1 || len(servers[0].Tools) != 1 {
		t.Fatalf("helper server did not connect: %+v", servers)
	}

	out, err := servers[0].Tools[0].Execute(context.Background(), map[string]any{"text": ""})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(out, "leaky-secret") {
		t.Errorf("child inherited MCP_SERVERS: %q", out)
	}
}
