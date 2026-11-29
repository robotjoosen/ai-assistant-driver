package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

const runMainEnv = "AI_ASSISTANT_DRIVER_RUN_MAIN"

// TestMain lets a test run the daemon's main in a child process, so its exit status can be read.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		os.Exit(0)
	}

	os.Exit(m.Run())
}

func TestMain_SetupFailureExitsNonZero(t *testing.T) {
	tests := []struct {
		name string
		env  []string
	}{
		{"configuration_invalid", []string{"ESP_HOME_ADDRESS=", "ESP_HOME_NAME=", "LLM_MODEL=m"}},
		{"mcp_servers_invalid", []string{"ESP_HOME_ADDRESS=127.0.0.1:1", "LLM_MODEL=m", "MCP_SERVERS=not json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), append([]string{runMainEnv + "=1"}, tt.env...)...)

			err := cmd.Run()

			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Errorf("main exited with %v, want exit status 1", err)
			}
		})
	}
}
