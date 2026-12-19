package llm

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeTool struct {
	name    string
	execute func(ctx context.Context) (string, error)
}

func (f fakeTool) Name() string               { return f.name }
func (f fakeTool) Description() string        { return "" }
func (f fakeTool) Parameters() map[string]any { return nil }

func (f fakeTool) Execute(ctx context.Context, _ map[string]any) (string, error) {
	return f.execute(ctx)
}

func TestToolExecutor_GetToolsIsSortedByName(t *testing.T) {
	executor := NewToolExecutor()

	for _, name := range []string{"weather", "home_light", "speedtest", "openwrt", "a", "z"} {
		executor.Register(fakeTool{name: name})
	}

	for range 20 {
		var names []string
		for _, tool := range executor.GetTools() {
			names = append(names, tool.Name())
		}

		if !slices.IsSorted(names) {
			t.Fatalf("tools not sorted: %v", names)
		}
	}
}

func TestToolExecutor_RegisterKeepsFirstToolWithAName(t *testing.T) {
	executor := NewToolExecutor()

	native := fakeTool{name: "set_volume", execute: func(context.Context) (string, error) { return "native", nil }}
	mcpTool := fakeTool{name: "set_volume", execute: func(context.Context) (string, error) { return "mcp", nil }}
	executor.Register(native, mcpTool)

	result := executor.Execute(context.Background(), ToolCall{ID: "1", Name: "set_volume"})
	if result.Result != "native" {
		t.Errorf("Execute() result = %q, want %q", result.Result, "native")
	}

	if got := len(executor.GetTools()); got != 1 {
		t.Errorf("GetTools() returned %d tools, want 1", got)
	}
}

func TestToolExecutor_ExecuteAllRunsConcurrentlyAndKeepsOrder(t *testing.T) {
	executor := NewToolExecutor()

	var started sync.WaitGroup
	started.Add(2)

	both := func(result string) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			started.Done()

			done := make(chan struct{})
			go func() { started.Wait(); close(done) }()

			select {
			case <-done:
				return result, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
	}

	executor.Register(
		fakeTool{name: "first", execute: both("one")},
		fakeTool{name: "second", execute: both("two")},
	)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	results := executor.ExecuteAll(ctx, []ToolCall{
		{ID: "1", Name: "first"},
		{ID: "2", Name: "second"},
		{ID: "3", Name: "missing"},
	})

	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}

	if results[0].CallID != "1" || results[0].Result != "one" || results[0].Error != nil {
		t.Errorf("unexpected result 0: %+v", results[0])
	}

	if results[1].CallID != "2" || results[1].Result != "two" || results[1].Error != nil {
		t.Errorf("unexpected result 1: %+v", results[1])
	}

	if results[2].CallID != "3" || results[2].Error == nil {
		t.Errorf("expected an error for the missing tool, got %+v", results[2])
	}
}

type directTool struct {
	fakeTool
}

func (directTool) Direct() bool { return true }

func TestToolExecutor_DirectReply(t *testing.T) {
	ok := func(result string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return result, nil }
	}

	executor := NewToolExecutor()
	executor.Register(
		directTool{fakeTool{name: "volume", execute: ok("Volume set.")}},
		directTool{fakeTool{name: "light", execute: ok("Light set.")}},
		fakeTool{name: "weather", execute: ok("Sunny.")},
	)

	call := func(name string) ToolCall { return ToolCall{ID: name, Name: name} }
	result := func(text string, err error) ToolResult { return ToolResult{Result: text, Error: err} }

	tests := []struct {
		name    string
		calls   []ToolCall
		results []ToolResult
		want    string
		wantOK  bool
	}{
		{"one_direct_tool", []ToolCall{call("volume")}, []ToolResult{result("Volume set.", nil)}, "Volume set.", true},
		{"two_direct_tools_are_joined", []ToolCall{call("volume"), call("light")},
			[]ToolResult{result("Volume set.", nil), result("Light set.", nil)}, "Volume set. Light set.", true},
		{"a_tool_that_is_not_direct", []ToolCall{call("weather")}, []ToolResult{result("Sunny.", nil)}, "", false},
		{"direct_mixed_with_other", []ToolCall{call("volume"), call("weather")},
			[]ToolResult{result("Volume set.", nil), result("Sunny.", nil)}, "", false},
		{"a_failed_tool", []ToolCall{call("volume")}, []ToolResult{result("", errors.New("boom"))}, "", false},
		{"an_empty_result", []ToolCall{call("volume")}, []ToolResult{result("", nil)}, "", false},
		{"an_unknown_tool", []ToolCall{call("missing")}, []ToolResult{result("x", nil)}, "", false},
		{"results_missing", []ToolCall{call("volume")}, nil, "", false},
		{"no_calls", nil, nil, "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := executor.DirectReply(tt.calls, tt.results)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("DirectReply() = %q, %v, want %q, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
