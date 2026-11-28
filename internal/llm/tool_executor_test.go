package llm

import (
	"context"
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

	// Map iteration is random, so repeat to catch an unsorted result.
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

func TestToolExecutor_ExecuteAllRunsConcurrentlyAndKeepsOrder(t *testing.T) {
	executor := NewToolExecutor()

	// Each tool waits until both have started, so sequential execution would deadlock.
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
