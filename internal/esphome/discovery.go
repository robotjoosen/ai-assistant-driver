package esphome

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/grandcat/zeroconf"
)

// serviceType is the mDNS service every ESPHome device with the native API advertises.
const serviceType = "_esphomelib._tcp"

// discoveryRetryDelay is the wait before browsing again after the browser failed to start,
// for example when no network interface is up yet at boot.
const discoveryRetryDelay = 5 * time.Second

// entryAddress returns host:port when entry is the device called name. ESPHome uses the node
// name as the service instance name. Only IPv4 is used: an IPv6 link-local address needs a zone.
func entryAddress(entry *zeroconf.ServiceEntry, name string) (string, bool) {
	if entry == nil || !strings.EqualFold(entry.Instance, name) {
		return "", false
	}

	for _, ip := range entry.AddrIPv4 {
		if ip4 := ip.To4(); ip4 != nil && entry.Port > 0 {
			return net.JoinHostPort(ip4.String(), strconv.Itoa(entry.Port)), true
		}
	}

	return "", false
}

// Discover listens for mDNS announcements of the ESPHome device called name and calls found with
// its address each time it is seen, until ctx ends. It blocks, so run it in a goroutine.
func Discover(ctx context.Context, name string, found func(address string)) {
	for {
		if err := browse(ctx, name, found); err != nil {
			slog.Warn("mDNS discovery failed, retrying", "error", err, "retry_in", discoveryRetryDelay)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(discoveryRetryDelay):
		}
	}
}

func browse(ctx context.Context, name string, found func(address string)) error {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return fmt.Errorf("creating mDNS resolver: %w", err)
	}

	entries := make(chan *zeroconf.ServiceEntry)
	if err := resolver.Browse(ctx, serviceType, "local.", entries); err != nil {
		return fmt.Errorf("browsing for %s: %w", serviceType, err)
	}

	for entry := range entries {
		if address, ok := entryAddress(entry, name); ok {
			found(address)
		}
	}

	return nil
}
