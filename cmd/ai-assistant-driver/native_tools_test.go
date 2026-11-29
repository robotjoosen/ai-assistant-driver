package main

import (
	"slices"
	"testing"

	"github.com/robotjoosen/ai-assistant-driver/internal/config"
)

func TestNewNativeTools_EachCallBuildsOneSet(t *testing.T) {
	want := []string{"get_router_clients", "get_router_network_status", "get_speedtest", "get_weather"}

	for call := range 2 {
		got := names(newNativeTools(&config.Config{}))
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("call %d: newNativeTools() = %v, want %v", call+1, got, want)
		}
	}
}
