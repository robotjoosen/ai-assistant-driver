package speedtest

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type speedtestTool struct {
	client *Client
}

// NewTool returns the tool that measures the internet download speed.
func NewTool(client *Client) llm.Tool {
	return &speedtestTool{client: client}
}

func (t *speedtestTool) Name() string {
	return "get_speedtest"
}

func (t *speedtestTool) Description() string {
	return "Run a speed test to measure internet download speed in Mbps."
}

func (t *speedtestTool) Parameters() map[string]any {
	return map[string]any{}
}

func (t *speedtestTool) Execute(ctx context.Context, args map[string]any) (string, error) {
	result, err := t.client.GetSpeedtest(ctx)
	if err != nil {
		slog.Error("speedtest failed", "error", err)
		return "", err
	}

	data, err := json.Marshal(result)
	if err != nil {
		return "", err
	}

	return string(data), nil
}
