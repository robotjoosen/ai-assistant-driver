package llm

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
)

type ToolExecutor struct {
	tools map[string]Tool
	mu    sync.RWMutex
}

func NewToolExecutor() *ToolExecutor {
	return &ToolExecutor{
		tools: make(map[string]Tool),
	}
}

// Register adds the tools. When a name is already taken the first tool keeps it, so native
// tools, registered before MCP tools, cannot be replaced by an MCP tool with the same name.
func (e *ToolExecutor) Register(tools ...Tool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, tool := range tools {
		if _, taken := e.tools[tool.Name()]; taken {
			slog.Warn("tool name already registered, keeping the first", "name", tool.Name())
			continue
		}

		e.tools[tool.Name()] = tool
		slog.Debug("registered tool", "name", tool.Name())
	}
}

func (e *ToolExecutor) ExecuteAll(ctx context.Context, calls []ToolCall) []ToolResult {
	if len(calls) == 0 {
		return nil
	}

	results := make([]ToolResult, len(calls))

	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Add(1)

		go func() {
			defer wg.Done()

			results[i] = e.Execute(ctx, call)
		}()
	}

	wg.Wait()

	return results
}

func (e *ToolExecutor) Execute(ctx context.Context, call ToolCall) ToolResult {
	e.mu.RLock()
	tool, exists := e.tools[call.Name]
	e.mu.RUnlock()

	if !exists {
		slog.Warn("tool not found", "name", call.Name)
		return ToolResult{
			CallID: call.ID,
			Result: "",
			Error:  fmt.Errorf("tool not found: %s", call.Name),
		}
	}

	slog.Info("executing tool", "name", call.Name, "id", call.ID)

	result, err := tool.Execute(ctx, call.Arguments)
	if err != nil {
		slog.Error("tool execution failed", "name", call.Name, "error", err)
		return ToolResult{
			CallID: call.ID,
			Result: "",
			Error:  err,
		}
	}

	slog.Info("tool executed successfully", "name", call.Name)

	return ToolResult{
		CallID: call.ID,
		Result: result,
		Error:  nil,
	}
}

// DirectReply returns the results joined into one reply when every call is to a DirectReplier tool
// that succeeded with a non-empty result. The model is asked to word the results otherwise.
func (e *ToolExecutor) DirectReply(calls []ToolCall, results []ToolResult) (string, bool) {
	if len(calls) == 0 || len(results) != len(calls) {
		return "", false
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	replies := make([]string, 0, len(calls))

	for i, call := range calls {
		direct, ok := e.tools[call.Name].(DirectReplier)
		if !ok || !direct.Direct() || results[i].Error != nil || results[i].Result == "" {
			return "", false
		}

		replies = append(replies, results[i].Result)
	}

	return strings.Join(replies, " "), true
}

// GetTools returns the tools sorted by name. A stable order keeps the request prefix identical
// between calls so the model server can reuse its prompt cache.
func (e *ToolExecutor) GetTools() []Tool {
	e.mu.RLock()
	defer e.mu.RUnlock()

	tools := make([]Tool, 0, len(e.tools))
	for _, tool := range e.tools {
		tools = append(tools, tool)
	}

	slices.SortFunc(tools, func(a, b Tool) int { return strings.Compare(a.Name(), b.Name()) })

	return tools
}
