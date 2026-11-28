package llm

import "context"

type Tool interface {
	Name() string
	Description() string
	Parameters() map[string]any
	Execute(ctx context.Context, args map[string]any) (string, error)
}

// DirectReplier is implemented by a tool whose result is already a sentence worth speaking as the
// reply. When every call of a round is to such tools and none failed, the model is not asked to
// put the result into words, which saves a round trip.
type DirectReplier interface {
	Direct() bool
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments map[string]any
}

type ToolResult struct {
	CallID string
	Result string
	Error  error
}

var globalTools = []Tool{}

func RegisterTool(t Tool) {
	globalTools = append(globalTools, t)
}

func GetTools() []Tool {
	return globalTools
}
