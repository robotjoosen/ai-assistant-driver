package mcp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

func TestParseServers(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int
		wantErr bool
	}{
		{"empty", "", 0, false},
		{"valid_stdio", `[{"name":"a","command":"npx","args":["x"],"env":{"K":"V"}}]`, 1, false},
		{"valid_url", `[{"name":"a","url":"http://localhost:1/mcp","voice":true}]`, 1, false},
		{"duplicate_name", `[{"name":"a","command":"x"},{"name":"a","url":"http://h"}]`, 0, true},
		{"neither_command_nor_url", `[{"name":"a"}]`, 0, true},
		{"both_command_and_url", `[{"name":"a","command":"x","url":"http://h"}]`, 0, true},
		{"empty_name", `[{"name":"","command":"x"}]`, 0, true},
		{"malformed_json", `[{`, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseServers(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseServers() error = %v, wantErr %v", err, tt.wantErr)
			}
			if len(got) != tt.want {
				t.Errorf("ParseServers() returned %d servers, want %d", len(got), tt.want)
			}
		})
	}
}

func TestParseServers_ErrorDoesNotLeakContent(t *testing.T) {
	_, err := ParseServers(`[{"name":"a","env":{"TOKEN":"s3cret"}}`)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks config content: %v", err)
	}
}

type echoIn struct {
	Text string `json:"text"`
}

// testTools connects an in-memory server exposing echo, fail and hang tools and
// returns the wrapped tools by name.
func testTools(t *testing.T) map[string]llm.Tool {
	t.Helper()

	ctx := context.Background()
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "v0"}, nil)

	sdk.AddTool(server, &sdk.Tool{Name: "echo", Description: "echoes text"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: in.Text},
				&sdk.TextContent{Text: "done"},
			}}, nil, nil
		})
	sdk.AddTool(server, &sdk.Tool{Name: "fail", Description: "always fails"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{
				IsError: true,
				Content: []sdk.Content{&sdk.TextContent{Text: "boom"}},
			}, nil, nil
		})
	sdk.AddTool(server, &sdk.Tool{Name: "hang", Description: "blocks until cancelled"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			<-ctx.Done()
			return nil, nil, ctx.Err()
		})

	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting server: %v", err)
	}
	t.Cleanup(func() {
		if err := serverSession.Close(); err != nil {
			t.Logf("closing server session: %v", err)
		}
	})

	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "v0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting client: %v", err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Logf("closing client session: %v", err)
		}
	})

	tools, err := listTools(ctx, "srv", session)
	if err != nil {
		t.Fatalf("listing tools: %v", err)
	}

	byName := make(map[string]llm.Tool, len(tools))
	for _, tool := range tools {
		byName[tool.Name()] = tool
	}

	return byName
}

func TestTool_NameIsPrefixedWithServer(t *testing.T) {
	tools := testTools(t)
	for _, name := range []string{"srv_echo", "srv_fail", "srv_hang"} {
		if _, ok := tools[name]; !ok {
			t.Errorf("tool %q not found, have %d tools", name, len(tools))
		}
	}
	if got := tools["srv_echo"].Description(); got != "echoes text" {
		t.Errorf("Description() = %q", got)
	}
}

func TestTool_ParametersIsSchemaMap(t *testing.T) {
	params := testTools(t)["srv_echo"].Parameters()
	if _, ok := params["properties"]; !ok {
		t.Errorf("Parameters() has no properties key: %v", params)
	}
}

func TestTool_ExecuteReturnsText(t *testing.T) {
	got, err := testTools(t)["srv_echo"].Execute(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got != "hi\ndone" {
		t.Errorf("Execute() = %q, want %q", got, "hi\ndone")
	}
}

func TestTool_ErrorResultBecomesError(t *testing.T) {
	_, err := testTools(t)["srv_fail"].Execute(context.Background(), map[string]any{"text": "x"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Execute() error = %v, want one carrying %q", err, "boom")
	}
}

func TestTool_ExecuteHonoursContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	tool := testTools(t)["srv_hang"]
	go func() {
		_, err := tool.Execute(ctx, map[string]any{"text": "x"})
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Error("Execute() returned no error after the context ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Execute() did not return after the context ended")
	}
}

func TestConnect_SkipsUnreachableServer(t *testing.T) {
	servers, closeAll := Connect(context.Background(), []ServerConfig{
		{Name: "gone", Command: "/nonexistent"},
	})
	if closeAll == nil {
		t.Fatal("closeAll is nil")
	}
	defer closeAll()

	if len(servers) != 0 {
		t.Errorf("Connect() returned %d servers, want 0", len(servers))
	}
}

// Not parallel: it swaps the default logger.
func TestConnect_ConnectFailureLogDoesNotLeakURL(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	servers, closeAll := Connect(context.Background(), []ServerConfig{
		{Name: "leaky", URL: "http://127.0.0.1:1/mcp?token=SECRET123"},
		{Name: "gone", Command: "/nonexistent-SECRET456", Args: []string{"--key=SECRET789"}},
	})
	defer closeAll()

	if len(servers) != 0 {
		t.Fatalf("Connect() returned %d servers, want 0", len(servers))
	}

	out := logs.String()
	for _, want := range []string{"leaky", "gone"} {
		if !strings.Contains(out, want) {
			t.Errorf("log does not name server %q: %s", want, out)
		}
	}
	for _, secret := range []string{"SECRET123", "SECRET456", "SECRET789"} {
		if strings.Contains(out, secret) {
			t.Errorf("log leaks %s: %s", secret, out)
		}
	}
}
