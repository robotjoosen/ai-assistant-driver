package openwrt

import (
	"context"
	"encoding/json"
	"fmt"
)

type networkStatusTool struct{}

func (t *networkStatusTool) Name() string {
	return "get_router_network_status"
}

func (t *networkStatusTool) Description() string {
	return "Report this host's view of the network: its interfaces and addresses, traffic counters, " +
		"WiFi interfaces, and DHCP leases if this host keeps a lease file. This is the host that " +
		"runs the assistant, not the router."
}

func (t *networkStatusTool) Parameters() map[string]any {
	return map[string]any{}
}

func (t *networkStatusTool) Execute(ctx context.Context, args map[string]any) (string, error) {
	result, err := json.Marshal(networkStatus(ctx))
	if err != nil {
		return "", fmt.Errorf("encoding network status: %w", err)
	}

	return string(result), nil
}
