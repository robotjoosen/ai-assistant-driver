package openwrt

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type clientsTool struct{}

// NewTools returns the tools that report this host's view of the network.
func NewTools() []llm.Tool {
	return []llm.Tool{&clientsTool{}, &networkStatusTool{}}
}

func (t *clientsTool) Name() string {
	return "get_router_clients"
}

func (t *clientsTool) Description() string {
	return "List the devices this host sees on its local network (its ARP table), with IP address, " +
		"MAC address and hostname when reverse DNS knows it. This is the view from the host that " +
		"runs the assistant, not the router's list of clients."
}

func (t *clientsTool) Parameters() map[string]any {
	return map[string]any{}
}

func (t *clientsTool) Execute(ctx context.Context, args map[string]any) (string, error) {
	devices, err := connectedClients(ctx)
	if err != nil {
		slog.Error("failed to get router clients", "error", err)
		return "", err
	}

	result, err := json.Marshal(devices)
	if err != nil {
		return "", err
	}

	return string(result), nil
}
