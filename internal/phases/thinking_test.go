package phases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/history"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type chatReply struct {
	response  string
	toolCalls []llm.ToolCall
}

type fakeChatClient struct {
	replies  []chatReply
	contexts []string
}

func (f *fakeChatClient) Chat(_ context.Context, _ string, conversationContext string, _ []llm.Tool) (string, []llm.ToolCall, error) {
	f.contexts = append(f.contexts, conversationContext)

	index := len(f.contexts) - 1
	if index >= len(f.replies) {
		index = len(f.replies) - 1
	}

	return f.replies[index].response, f.replies[index].toolCalls, nil
}

type fakeTool struct {
	runs int
	err  error
}

func (f *fakeTool) Name() string               { return "fake" }
func (f *fakeTool) Description() string        { return "fake tool" }
func (f *fakeTool) Parameters() map[string]any { return map[string]any{} }

func (f *fakeTool) Execute(_ context.Context, _ map[string]any) (string, error) {
	f.runs++

	return "ok", f.err
}

func newThinkingPhaseWithTool(client llm.Client, manager *history.ConversationManager, tool llm.Tool) *ThinkingPhase {
	executor := llm.NewToolExecutor()
	executor.Register(tool)

	return NewThinkingPhase(client, manager, executor)
}

var fakeToolCall = []llm.ToolCall{{ID: "1", Name: "fake"}}

func TestThinkingPhase_PrependsHint(t *testing.T) {
	manager, err := history.NewConversationManager(filepath.Join(t.TempDir(), "history.json"), nil)
	if err != nil {
		t.Fatalf("NewConversationManager() error = %v", err)
	}
	manager.AddMessageFrom("", "earlier question", "earlier answer")

	client := &fakeChatClient{replies: []chatReply{{response: "done"}}}
	phase := newThinkingPhaseWithTool(client, manager, &fakeTool{})

	if got := phase.Run(context.Background(), "hello", "be brief"); got != "done" {
		t.Fatalf("Run() = %q, want %q", got, "done")
	}

	got := client.contexts[0]
	if !strings.HasPrefix(got, "be brief\n\n") {
		t.Errorf("context should start with the hint, got %q", got)
	}
	if !strings.Contains(got, "earlier question") {
		t.Errorf("context should keep the history, got %q", got)
	}
}

func TestThinkingPhase_HintAloneWhenContextEmpty(t *testing.T) {
	client := &fakeChatClient{replies: []chatReply{{response: "done"}}}
	phase := newThinkingPhaseWithTool(client, nil, &fakeTool{})

	phase.Run(context.Background(), "hello", "be brief")

	if client.contexts[0] != "be brief" {
		t.Errorf("context = %q, want %q", client.contexts[0], "be brief")
	}
}

func TestThinkingPhase_StopsAfterMaxToolRounds(t *testing.T) {
	tool := &fakeTool{}
	client := &fakeChatClient{replies: []chatReply{{toolCalls: fakeToolCall}}}
	phase := newThinkingPhaseWithTool(client, nil, tool)

	if got := phase.Run(context.Background(), "hello", ""); got != ErrorResponse {
		t.Errorf("Run() = %q, want %q", got, ErrorResponse)
	}
	if tool.runs != MaxToolRounds {
		t.Errorf("tool ran %d times, want %d", tool.runs, MaxToolRounds)
	}
}

func TestThinkingPhase_ToolErrorIsPassedToModel(t *testing.T) {
	tool := &fakeTool{err: errors.New("boom")}
	client := &fakeChatClient{replies: []chatReply{
		{toolCalls: fakeToolCall},
		{response: "recovered"},
	}}
	phase := newThinkingPhaseWithTool(client, nil, tool)

	if got := phase.Run(context.Background(), "hello", ""); got != "recovered" {
		t.Fatalf("Run() = %q, want %q", got, "recovered")
	}
	if !strings.Contains(client.contexts[1], "Error: boom") {
		t.Errorf("second context should contain the tool error, got %q", client.contexts[1])
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()

	buf := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return buf
}

func logLines(t *testing.T, buf *syncBuffer, msg string) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		if record["msg"] == msg {
			lines = append(lines, record)
		}
	}

	return lines
}

func requireNonNegativeInt(t *testing.T, record map[string]any, key string) float64 {
	t.Helper()

	value, ok := record[key].(float64)
	if !ok || value < 0 || value != math.Trunc(value) {
		t.Fatalf("%s = %v in %v, want an integer >= 0", key, record[key], record)
	}

	return value
}

func TestThinkingPhase_LogsLLMAndToolTimings(t *testing.T) {
	buf := captureLogs(t)
	client := &fakeChatClient{replies: []chatReply{
		{toolCalls: fakeToolCall},
		{response: "done"},
	}}
	phase := newThinkingPhaseWithTool(client, nil, &fakeTool{})

	phase.Run(context.Background(), "hello", "")

	llmCalls := logLines(t, buf, "llm call")
	if len(llmCalls) != 2 {
		t.Fatalf("got %d llm call lines, want 2", len(llmCalls))
	}
	wants := []struct {
		round     float64
		toolCalls float64
		hasText   bool
	}{{0, 1, false}, {1, 0, true}}
	for i, want := range wants {
		line := llmCalls[i]
		requireNonNegativeInt(t, line, "duration_ms")
		if got := requireNonNegativeInt(t, line, "round"); got != want.round {
			t.Errorf("llm call %d round = %v, want %v", i, got, want.round)
		}
		if got := requireNonNegativeInt(t, line, "tool_calls"); got != want.toolCalls {
			t.Errorf("llm call %d tool_calls = %v, want %v", i, got, want.toolCalls)
		}
		if got := line["has_text"]; got != want.hasText {
			t.Errorf("llm call %d has_text = %v, want %v", i, got, want.hasText)
		}
	}

	batches := logLines(t, buf, "tool batch")
	if len(batches) != 1 {
		t.Fatalf("got %d tool batch lines, want 1", len(batches))
	}
	requireNonNegativeInt(t, batches[0], "duration_ms")
	if got := requireNonNegativeInt(t, batches[0], "round"); got != 0 {
		t.Errorf("tool batch round = %v, want 0", got)
	}
	if got := requireNonNegativeInt(t, batches[0], "count"); got != 1 {
		t.Errorf("tool batch count = %v, want 1", got)
	}
}

type directFakeTool struct {
	fakeTool
}

func (*directFakeTool) Direct() bool { return true }

func TestThinkingPhase_SpeaksADirectToolResultWithoutAskingTheModelAgain(t *testing.T) {
	client := &fakeChatClient{replies: []chatReply{
		{toolCalls: fakeToolCall},
		{response: "the model's own wording"},
	}}
	tool := &directFakeTool{}

	got := newThinkingPhaseWithTool(client, nil, tool).Run(context.Background(), "do it", "")

	if got != "ok" {
		t.Errorf("response = %q, want the tool result", got)
	}

	if len(client.contexts) != 1 || tool.runs != 1 {
		t.Errorf("model called %d times, tool ran %d times, want 1 and 1", len(client.contexts), tool.runs)
	}
}

func TestThinkingPhase_AsksTheModelWhenADirectToolFails(t *testing.T) {
	client := &fakeChatClient{replies: []chatReply{
		{toolCalls: fakeToolCall},
		{response: "that did not work"},
	}}
	tool := &directFakeTool{fakeTool{err: errors.New("boom")}}

	got := newThinkingPhaseWithTool(client, nil, tool).Run(context.Background(), "do it", "")

	if got != "that did not work" || len(client.contexts) != 2 {
		t.Errorf("response = %q after %d model calls, want the model's explanation after 2", got, len(client.contexts))
	}
}
