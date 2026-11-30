package mcp

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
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

	sdk.AddTool(server, &sdk.Tool{Name: "pid", Description: "reports the server's process id"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: strconv.Itoa(os.Getpid())},
			}}, nil, nil
		})

	sdk.AddTool(server, &sdk.Tool{Name: "exit", Description: "notes the call in the file named by text, then exits"},
		func(ctx context.Context, req *sdk.CallToolRequest, in echoIn) (*sdk.CallToolResult, any, error) {
			file, err := os.OpenFile(in.Text, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, nil, err
			}
			if _, err := file.WriteString("called\n"); err != nil {
				return nil, nil, err
			}
			if err := file.Close(); err != nil {
				return nil, nil, err
			}
			os.Exit(1)

			return nil, nil, nil
		})

	if err := server.Run(context.Background(), &sdk.StdioTransport{}); err != nil {
		t.Fatalf("helper server: %v", err)
	}
}

// connectHelper starts the helper as a stdio server and returns its tools by name.
func connectHelper(t *testing.T) map[string]llm.Tool {
	t.Helper()

	servers, closeAll := Connect(context.Background(), []ServerConfig{{
		Name:    "helper",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperServer$"},
		Env:     map[string]string{helperEnvVar: "1"},
	}})
	t.Cleanup(closeAll)

	if len(servers) != 1 {
		t.Fatalf("helper server did not connect: %+v", servers)
	}

	tools := make(map[string]llm.Tool, len(servers[0].Tools))
	for _, tool := range servers[0].Tools {
		tools[tool.Name()] = tool
	}

	return tools
}

func TestConnect_StdioChildDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("MCP_SERVERS", "leaky-secret")

	out, err := connectHelper(t)["helper_env"].Execute(context.Background(), map[string]any{"text": ""})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(out, "leaky-secret") {
		t.Errorf("child inherited MCP_SERVERS: %q", out)
	}
}

func helperPID(t *testing.T, tool llm.Tool) int {
	t.Helper()

	out, err := tool.Execute(context.Background(), map[string]any{"text": ""})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	pid, err := strconv.Atoi(out)
	if err != nil {
		t.Fatalf("pid tool returned %q: %v", out, err)
	}

	return pid
}

func TestTool_ReconnectsAfterStdioServerDies(t *testing.T) {
	tools := connectHelper(t)
	oldPID := helperPID(t, tools["helper_pid"])

	if err := syscall.Kill(oldPID, syscall.SIGKILL); err != nil {
		t.Fatalf("killing helper server: %v", err)
	}
	// Wait until the client has seen the exit, so the calls below are refused before sending.
	if err := tools["helper_pid"].(*tool).conn.current().Wait(); err != nil {
		t.Logf("old session ended: %v", err)
	}

	// Two calls at once must share one new process.
	results := make(chan string, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()

			out, err := tools["helper_pid"].Execute(context.Background(), map[string]any{"text": ""})
			if err != nil {
				t.Errorf("Execute after the crash: %v", err)
			}
			results <- out
		}()
	}
	wg.Wait()

	first, second := <-results, <-results
	if t.Failed() {
		return
	}
	if first == strconv.Itoa(oldPID) || first != second {
		t.Errorf("pids after the crash = %s and %s, want one new process (old was %d)", first, second, oldPID)
	}

	// The old process must be gone, not left behind as a zombie.
	if err := syscall.Kill(oldPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("old server process %d still exists (signal 0: %v), want its session closed", oldPID, err)
	}
}

func TestTool_DoesNotRetryACallTheServerDiedDuring(t *testing.T) {
	tools := connectHelper(t)
	oldPID := helperPID(t, tools["helper_pid"])
	callLog := t.TempDir() + "/calls"

	_, err := tools["helper_exit"].Execute(context.Background(), map[string]any{"text": callLog})
	if err == nil || !strings.Contains(err.Error(), "may or may not have run") {
		t.Fatalf("Execute error = %v, want one saying the call may have run", err)
	}

	calls, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("reading call log: %v", err)
	}
	if got := strings.Count(string(calls), "called"); got != 1 {
		t.Errorf("tool ran %d times, want 1 (no retry after the server died mid-call)", got)
	}

	if newPID := helperPID(t, tools["helper_pid"]); newPID == oldPID {
		t.Errorf("next call reached old process %d, want a reconnected server", oldPID)
	}
}
