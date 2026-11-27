package phases

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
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
	manager.AddMessage("earlier question", "earlier answer")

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
