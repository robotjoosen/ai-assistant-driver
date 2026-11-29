package esphome

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
)

func TestEntryAddress(t *testing.T) {
	ipv4 := net.ParseIP("192.168.2.49")
	ipv6 := net.ParseIP("fe80::1")

	tests := []struct {
		name   string
		entry  *zeroconf.ServiceEntry
		want   string
		wantOK bool
	}{
		{"match", &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "esphome-web-4de0bc"}, AddrIPv4: []net.IP{ipv4}, Port: 6053}, "192.168.2.49:6053", true},
		{"match_ignores_case", &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "ESPHome-Web-4DE0BC"}, AddrIPv4: []net.IP{ipv4}, Port: 6053}, "192.168.2.49:6053", true},
		{"other_device", &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "kitchen"}, AddrIPv4: []net.IP{ipv4}, Port: 6053}, "", false},
		{"ipv6_only", &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "esphome-web-4de0bc"}, AddrIPv6: []net.IP{ipv6}, Port: 6053}, "", false},
		{"no_port", &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "esphome-web-4de0bc"}, AddrIPv4: []net.IP{ipv4}}, "", false},
		{"nil_entry", nil, "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := entryAddress(tt.entry, "esphome-web-4de0bc")
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("entryAddress() = %q, %v; want %q, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// A discovery announcement must end the retry wait at once and move the client to the new address.
func TestClient_DiscoveryCutsRetryWaitShort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	accepted := make(chan struct{}, 10)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
			accepted <- struct{}{}
		}
	}()

	client := NewClient("", ReconnectConfig{InitialDelay: time.Hour, MaxDelay: time.Hour, Multiplier: 2})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = client.ConnectWithRetry(ctx)
	}()

	// Without an address the client waits an hour; the announcement must start the dial.
	client.setAddress(listener.Addr().String())

	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not dial the discovered address")
	}

	if got := client.Address(); got != listener.Addr().String() {
		t.Errorf("Address() = %q, want %q", got, listener.Addr().String())
	}
}

func TestClient_StartDiscoverySlowsTimedRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client := NewClient("")
	if client.reconnectConfig.MaxDelay >= discoveredMaxDelay {
		t.Fatalf("precondition: default MaxDelay %v should be below %v", client.reconnectConfig.MaxDelay, discoveredMaxDelay)
	}

	client.StartDiscovery(ctx, "esphome-web-4de0bc")

	if client.reconnectConfig.MaxDelay != discoveredMaxDelay {
		t.Errorf("MaxDelay = %v, want %v", client.reconnectConfig.MaxDelay, discoveredMaxDelay)
	}
}
