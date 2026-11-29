package openwrt

import "github.com/robotjoosen/ai-assistant-driver/internal/llm"

func Register() {
	llm.RegisterTool(&clientsTool{})
	llm.RegisterTool(&networkStatusTool{})
}
