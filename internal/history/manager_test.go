package history

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type mockLLMClient struct {
	response string
	err      error
}

func (m *mockLLMClient) Chat(ctx context.Context, prompt string, context string, tools []llm.Tool) (string, []llm.ToolCall, error) {
	return m.response, nil, m.err
}

func TestNewConversationManager_EmptyDirectory(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if mgr.totalCount != 0 {
		t.Errorf("expected totalCount 0, got %d", mgr.totalCount)
	}

	if mgr.summary != "" {
		t.Errorf("expected empty summary, got %q", mgr.summary)
	}

	if len(mgr.buffer) != 0 {
		t.Errorf("expected empty buffer, got %d messages", len(mgr.buffer))
	}
}

func TestConversationManager_AddMessageFrom(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("", "Hello", "Hi there!")

	if mgr.totalCount != 1 {
		t.Errorf("expected totalCount 1, got %d", mgr.totalCount)
	}

	if len(mgr.buffer) != 1 {
		t.Errorf("expected buffer length 1, got %d", len(mgr.buffer))
	}

	if mgr.buffer[0].Transcript != "Hello" {
		t.Errorf("expected transcript 'Hello', got %q", mgr.buffer[0].Transcript)
	}

	if mgr.buffer[0].Response != "Hi there!" {
		t.Errorf("expected response 'Hi there!', got %q", mgr.buffer[0].Response)
	}
}

func TestConversationManager_BufferOverflow(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for i := 0; i < 15; i++ {
		mgr.AddMessageFrom("",
			strings.Repeat("x", 10),
			strings.Repeat("y", 10),
		)
	}

	if len(mgr.buffer) != 10 {
		t.Errorf("expected buffer length 10, got %d", len(mgr.buffer))
	}

	if mgr.buffer[0].Transcript != strings.Repeat("x", 10) {
		t.Errorf("expected first message to be the 6th (index 5), got %q", mgr.buffer[0].Transcript)
	}

	if mgr.buffer[9].Transcript != strings.Repeat("x", 10) {
		t.Errorf("expected last message to be the 15th (index 14), got %q", mgr.buffer[9].Transcript)
	}
}

func TestConversationManager_GetContext_Empty(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ctx := mgr.GetContext("Current message")
	if ctx != "" {
		t.Errorf("expected empty context, got %q", ctx)
	}
}

func TestConversationManager_GetContext_WithMessages(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("", "What's the weather?", "It's sunny today.")
	mgr.AddMessageFrom("", "What about tomorrow?", "Tomorrow will be cloudy.")

	ctx := mgr.GetContext("Do I need an umbrella?")

	if !strings.Contains(ctx, "## Conversation Context") {
		t.Error("expected context to contain header")
	}

	if !strings.Contains(ctx, "What's the weather?") {
		t.Error("expected context to contain first message")
	}

	if !strings.Contains(ctx, "What about tomorrow?") {
		t.Error("expected context to contain second message")
	}

	if !strings.Contains(ctx, "Current request: Do I need an umbrella?") {
		t.Error("expected context to contain current request")
	}
}

func TestConversationManager_GetContext_WithSummary(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.summary = "User prefers Celsius temperature."

	ctx := mgr.GetContext("What's the temperature?")

	if !strings.Contains(ctx, "Previous summary:") {
		t.Error("expected context to contain summary header")
	}

	if !strings.Contains(ctx, "User prefers Celsius temperature.") {
		t.Error("expected context to contain summary content")
	}
}

func TestConversationManager_Persistence(t *testing.T) {
	tempDir := t.TempDir()

	{
		mgr, err := NewConversationManager(tempDir, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		mgr.AddMessageFrom("", "Hello", "Hi there!")
		mgr.AddMessageFrom("", "How are you?", "I'm good, thanks!")

		mgr.mu.Lock()
		mgr.summary = "User is polite."
		mgr.mu.Unlock()

		if err := mgr.save(); err != nil {
			t.Fatalf("failed to save: %v", err)
		}
	}

	{
		mgr2, err := NewConversationManager(tempDir, nil)
		if err != nil {
			t.Fatalf("unexpected error on reload: %v", err)
		}

		if mgr2.totalCount != 2 {
			t.Errorf("expected totalCount 2, got %d", mgr2.totalCount)
		}

		if mgr2.summary != "User is polite." {
			t.Errorf("expected summary 'User is polite.', got %q", mgr2.summary)
		}

		if len(mgr2.buffer) != 2 {
			t.Errorf("expected buffer length 2, got %d", len(mgr2.buffer))
		}
	}
}

func TestConversationManager_AtomicWrite(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("", "Test", "Result")

	tmpPath := filepath.Join(tempDir, "conversation_history.tmp")
	if _, err := os.Stat(tmpPath); err == nil {
		t.Error("temp file should not exist after successful write")
	}

	finalPath := filepath.Join(tempDir, "conversation_history.json")
	if _, err := os.Stat(finalPath); err != nil {
		t.Errorf("final file should exist: %v", err)
	}
}

func TestConversationManager_SummarizationTrigger(t *testing.T) {
	tempDir := t.TempDir()

	mockClient := &mockLLMClient{
		response: "This is a summary.",
	}

	mgr, err := NewConversationManager(tempDir, mockClient)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for i := 0; i < 10; i++ {
		mgr.AddMessageFrom("", "Message", "Response")
	}

	waitFor(t, 5*time.Second, func() bool { return summaryOf(mgr) == "This is a summary." })
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()

	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.After(timeout)

	for !condition() {
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatalf("condition not met within %s", timeout)
		}
	}
}

func TestConversationManager_SummarizationSkipOnError(t *testing.T) {
	tempDir := t.TempDir()

	mockClient := &mockLLMClient{
		response: "leaked partial summary",
		err:      assertAnError(),
	}

	mgr, err := NewConversationManager(tempDir, mockClient)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for i := 0; i < 9; i++ {
		mgr.AddMessageFrom("", "Message", "Response")
	}
	mgr.summarize()

	if got := summaryOf(mgr); got != "" {
		t.Errorf("expected summary to remain empty on error, got %q", got)
	}
}

func assertAnError() error {
	return &customError{}
}

type customError struct{}

func (e *customError) Error() string {
	return "mock error"
}

func summaryOf(mgr *ConversationManager) string {
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()

	return mgr.summary
}

func TestAddMessageFrom_StoresOriginAndPersists(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("voice", "Hello", "Hi there!")

	mgr2, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error on reload: %v", err)
	}

	if len(mgr2.buffer) != 1 {
		t.Fatalf("expected buffer length 1, got %d", len(mgr2.buffer))
	}

	if mgr2.buffer[0].Origin != "voice" {
		t.Errorf("expected origin 'voice', got %q", mgr2.buffer[0].Origin)
	}
}

func TestAddMessageFrom_SharedHistoryKeepsOrder(t *testing.T) {
	mgr, err := NewConversationManager(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("voice", "one", "r1")
	mgr.AddMessageFrom("ssh:abc", "two", "r2")
	mgr.AddMessageFrom("", "three", "r3")

	wantOrigins := []string{"voice", "ssh:abc", ""}
	wantTranscripts := []string{"one", "two", "three"}

	if len(mgr.buffer) != len(wantOrigins) {
		t.Fatalf("expected %d messages, got %d", len(wantOrigins), len(mgr.buffer))
	}

	for i, msg := range mgr.buffer {
		if msg.Origin != wantOrigins[i] || msg.Transcript != wantTranscripts[i] {
			t.Errorf("message %d: got origin %q transcript %q, want %q %q",
				i, msg.Origin, msg.Transcript, wantOrigins[i], wantTranscripts[i])
		}
	}

	ctx := mgr.GetContext("now")
	for _, want := range []string{
		"1. [voice] User: \"one\"",
		"2. [ssh] User: \"two\"",
		"3. User: \"three\"",
	} {
		if !strings.Contains(ctx, want) {
			t.Errorf("history text missing %q, got %q", want, ctx)
		}
	}
	if strings.Contains(ctx, "ssh:abc") || strings.Contains(ctx, "3. [") {
		t.Errorf("session id or a label on a legacy entry leaked into history text: %q", ctx)
	}
}

func TestLoad_FileWithoutOriginStillLoads(t *testing.T) {
	tempDir := t.TempDir()

	oldJSON := `{
  "summary": "old",
  "messages": [
    {"transcript": "Hello", "response": "Hi", "timestamp": "2026-01-01T00:00:00Z"}
  ],
  "totalMessageCount": 1
}`
	path := filepath.Join(tempDir, "conversation_history.json")
	if err := os.WriteFile(path, []byte(oldJSON), 0644); err != nil {
		t.Fatalf("failed to write fixture: %v", err)
	}

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(mgr.buffer) != 1 {
		t.Fatalf("expected buffer length 1, got %d", len(mgr.buffer))
	}

	if mgr.buffer[0].Origin != "" || mgr.buffer[0].Transcript != "Hello" {
		t.Errorf("unexpected loaded message: %+v", mgr.buffer[0])
	}
}

func TestConversationManager_ConcurrentSavesKeepFileValid(t *testing.T) {
	const writers = 50

	for round := 0; round < 20; round++ {
		dir := t.TempDir()

		mgr, err := NewConversationManager(dir, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < writers; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				mgr.AddMessageFrom("voice", "question", "answer")
			}()
			go func() {
				defer wg.Done()
				if err := mgr.save(); err != nil {
					t.Errorf("save: %v", err)
				}
			}()
		}
		wg.Wait()

		reloaded, err := NewConversationManager(dir, nil)
		if err != nil {
			t.Fatalf("unexpected error on reload: %v", err)
		}

		if reloaded.totalCount != writers {
			t.Fatalf("round %d: reloaded totalCount = %d, want %d", round, reloaded.totalCount, writers)
		}
	}
}

func TestConversationManager_HistoryIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")

	mgr, err := NewConversationManager(dir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mgr.AddMessageFrom("ssh:abc", "secret", "reply")

	tests := []struct {
		name string
		path string
		want os.FileMode
	}{
		{"directory", dir, 0o700},
		{"file", filepath.Join(dir, "conversation_history.json"), 0o600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := os.Stat(tt.path)
			if err != nil {
				t.Fatalf("stat: %v", err)
			}

			if got := info.Mode().Perm(); got != tt.want {
				t.Errorf("mode = %o, want %o", got, tt.want)
			}
		})
	}
}

func TestConversationManager_RememberAndForget(t *testing.T) {
	tempDir := t.TempDir()

	mgr, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	first, err := mgr.Remember("voice", "  The user's name is Roald.  ")
	if err != nil {
		t.Fatalf("Remember() error = %v", err)
	}
	second, err := mgr.Remember("ssh", "The user prefers Celsius.")
	if err != nil {
		t.Fatalf("Remember() error = %v", err)
	}
	if first.ID != 1 || second.ID != 2 || first.Text != "The user's name is Roald." {
		t.Fatalf("got facts %+v and %+v", first, second)
	}

	ctx := mgr.GetContext("Who am I?")
	for _, want := range []string{"#1 [voice] The user's name is Roald.", "#2 [ssh] The user prefers Celsius."} {
		if !strings.Contains(ctx, want) {
			t.Errorf("context lacks %q:\n%s", want, ctx)
		}
	}

	if _, err := mgr.Forget(1); err != nil {
		t.Fatalf("Forget() error = %v", err)
	}
	if _, err := mgr.Forget(1); !errors.Is(err, ErrFactNotFound) {
		t.Errorf("second Forget() error = %v, want ErrFactNotFound", err)
	}

	reloaded, err := NewConversationManager(tempDir, nil)
	if err != nil {
		t.Fatalf("reload error: %v", err)
	}
	if len(reloaded.facts) != 1 || reloaded.facts[0].ID != 2 {
		t.Errorf("reloaded facts = %+v, want only #2", reloaded.facts)
	}

	third, err := reloaded.Remember("ssh", "Another fact.")
	if err != nil || third.ID != 3 {
		t.Errorf("Remember() after reload = %+v, %v; want id 3 (ids are not reused)", third, err)
	}
}

func TestConversationManager_RememberRejects(t *testing.T) {
	mgr, err := NewConversationManager(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, err := mgr.Remember("ssh", "   "); !errors.Is(err, ErrFactEmpty) {
		t.Errorf("empty fact error = %v, want ErrFactEmpty", err)
	}
	if _, err := mgr.Remember("ssh", strings.Repeat("a", MaxFactLength+1)); !errors.Is(err, ErrFactTooLong) {
		t.Errorf("long fact error = %v, want ErrFactTooLong", err)
	}

	for i := range MaxFacts {
		if _, err := mgr.Remember("ssh", fmt.Sprintf("fact %d", i)); err != nil {
			t.Fatalf("Remember(%d) error = %v", i, err)
		}
	}
	if _, err := mgr.Remember("ssh", "one too many"); !errors.Is(err, ErrMemoryFull) {
		t.Errorf("full memory error = %v, want ErrMemoryFull", err)
	}
}
