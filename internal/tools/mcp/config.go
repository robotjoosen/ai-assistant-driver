// Package mcp exposes the tools of MCP servers as llm.Tool values.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ServerConfig describes one MCP server: either a stdio subprocess (Command)
// or a Streamable HTTP endpoint (URL).
type ServerConfig struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	// Voice opts the server in for the voice channel. Off by default: anything the microphone
	// hears must not trigger a tool unless the owner allows it.
	Voice bool `json:"voice"`
}

// ParseServers parses a JSON array of server configs. An empty string means no
// servers. Errors never include the raw input, which may hold secrets in Env.
func ParseServers(raw string) ([]ServerConfig, error) {
	if raw == "" {
		return nil, nil
	}

	var cfgs []ServerConfig
	if err := json.Unmarshal([]byte(raw), &cfgs); err != nil {
		return nil, errors.New("MCP_SERVERS is not a valid JSON array of server objects")
	}

	seen := make(map[string]bool, len(cfgs))
	for i, cfg := range cfgs {
		switch {
		case cfg.Name == "":
			return nil, fmt.Errorf("MCP server %d has no name", i)
		case seen[cfg.Name]:
			return nil, fmt.Errorf("MCP server name %q is used twice", cfg.Name)
		case (cfg.Command == "") == (cfg.URL == ""):
			return nil, fmt.Errorf("MCP server %q needs exactly one of command and url", cfg.Name)
		}
		seen[cfg.Name] = true
	}

	return cfgs, nil
}
