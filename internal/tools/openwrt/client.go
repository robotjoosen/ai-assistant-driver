package openwrt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// hostnameLookupTimeout bounds each reverse lookup, so an unreachable resolver cannot stall the tool.
const hostnameLookupTimeout = 2 * time.Second

// lookupAddrFunc returns the names for an IP address, like net.Resolver.LookupAddr.
type lookupAddrFunc func(ctx context.Context, ip string) ([]string, error)

func lookupHostname(ctx context.Context, ip string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, hostnameLookupTimeout)
	defer cancel()

	return net.DefaultResolver.LookupAddr(ctx, ip)
}

type Device struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac"`
	Hostname  string `json:"hostname,omitempty"`
	Interface string `json:"interface,omitempty"`
}

type NetworkStatus struct {
	Interfaces []InterfaceStatus `json:"interfaces"`
	Traffic    []TrafficStats    `json:"traffic"`
	WiFi       []WiFiStatus      `json:"wifi"`
	DHCPLeases []DHCPLease       `json:"dhcp_leases"`
}

type InterfaceStatus struct {
	Name    string `json:"name"`
	IP      string `json:"ip,omitempty"`
	Netmask string `json:"netmask,omitempty"`
	Gateway string `json:"gateway,omitempty"`
	Up      bool   `json:"up"`
	MTU     int    `json:"mtu,omitempty"`
	MAC     string `json:"mac,omitempty"`
}

type TrafficStats struct {
	Interface string `json:"interface"`
	RxBytes   uint64 `json:"rx_bytes"`
	TxBytes   uint64 `json:"tx_bytes"`
	RxPackets uint64 `json:"rx_packets"`
	TxPackets uint64 `json:"tx_packets"`
	RxErrors  uint64 `json:"rx_errors"`
	TxErrors  uint64 `json:"tx_errors"`
}

type WiFiStatus struct {
	SSID     string        `json:"ssid,omitempty"`
	Channel  int           `json:"channel"`
	Mode     string        `json:"mode"`
	Signal   int           `json:"signal"`
	Clients  int           `json:"clients"`
	Device   string        `json:"device"`
	Stations []WiFiStation `json:"stations,omitempty"`
}

type WiFiStation struct {
	MAC      string `json:"mac"`
	Signal   int    `json:"signal"`
	IP       string `json:"ip,omitempty"`
	Hostname string `json:"hostname,omitempty"`
}

type DHCPLease struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Hostname string `json:"hostname,omitempty"`
	Expires  string `json:"expires"`
}

// connectedClients lists the neighbours in this host's ARP table.
func connectedClients(ctx context.Context) ([]Device, error) {
	arpFile, err := os.Open("/proc/net/arp")
	if err != nil {
		return nil, fmt.Errorf("failed to open /proc/net/arp: %w", err)
	}
	defer arpFile.Close()

	return parseARP(ctx, arpFile, lookupHostname)
}

// parseARP reads /proc/net/arp, whose first line is a header, and looks up each address's
// hostname. An address without a PTR record gets no hostname.
func parseARP(ctx context.Context, r io.Reader, lookup lookupAddrFunc) ([]Device, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read ARP table: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		return nil, nil
	}

	var devices []Device
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}

		device := Device{IP: fields[0], MAC: fields[3], Interface: fields[5]}
		if device.MAC == "00:00:00:00:00:00" {
			continue
		}

		names, err := lookup(ctx, device.IP)
		if err != nil {
			slog.Debug("no hostname for neighbour", "ip", device.IP, "error", err)
		} else if len(names) > 0 {
			device.Hostname = strings.TrimSuffix(names[0], ".")
		}

		devices = append(devices, device)
	}

	return devices, nil
}

// networkStatus reports this host's interfaces, traffic, WiFi and DHCP leases.
func networkStatus(ctx context.Context) *NetworkStatus {
	return &NetworkStatus{
		Interfaces: localInterfaces(ctx),
		Traffic:    trafficStats(),
		WiFi:       localWiFiStatus(ctx),
		DHCPLeases: localDHCPLeases(),
	}
}

func trafficStats() []TrafficStats {
	procNetDev, err := os.Open("/proc/net/dev")
	if err != nil {
		slog.Debug("failed to open /proc/net/dev", "error", err)
		return nil
	}
	defer procNetDev.Close()

	stats, err := parseNetDev(procNetDev)
	if err != nil {
		slog.Debug("failed to read /proc/net/dev", "error", err)
	}

	return stats
}

// parseNetDev reads /proc/net/dev, whose first two lines are a header.
func parseNetDev(r io.Reader) ([]TrafficStats, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read traffic counters: %w", err)
	}

	lines := strings.Split(string(data), "\n")
	if len(lines) < 3 {
		return nil, nil
	}

	var stats []TrafficStats
	for _, line := range lines[2:] {
		// A counter wider than its column touches the colon ("eth0:123456789"), so cut on it.
		name, rest, found := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		if !found || len(fields) < 16 {
			continue
		}

		if name == "lo" || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "docker") {
			continue
		}

		var counters [16]uint64
		valid := true
		for i := range counters {
			value, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				slog.Debug("skipping unreadable traffic counters", "interface", name, "error", err)
				valid = false
				break
			}
			counters[i] = value
		}
		if !valid {
			continue
		}

		stats = append(stats, TrafficStats{
			Interface: name,
			RxBytes:   counters[0],
			RxPackets: counters[1],
			RxErrors:  counters[2],
			TxBytes:   counters[8],
			TxPackets: counters[9],
			TxErrors:  counters[10],
		})
	}

	return stats, nil
}

func localInterfaces(ctx context.Context) []InterfaceStatus {
	output, err := exec.CommandContext(ctx, "ip", "-j", "addr", "show").Output()
	if err != nil {
		slog.Debug("failed to run ip addr", "error", err)
		return nil
	}

	return parseIPAddr(output)
}

// parseIPAddr reads the output of `ip -j addr show`. The top-level address is the link's MAC;
// the IP addresses are in addr_info. Each interface reports its first IPv4 address.
func parseIPAddr(output []byte) []InterfaceStatus {
	var ifaces []struct {
		Name     string `json:"ifname"`
		MAC      string `json:"address"`
		MTU      int    `json:"mtu"`
		State    string `json:"operstate"`
		AddrInfo []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}

	if err := json.Unmarshal(output, &ifaces); err != nil {
		slog.Debug("failed to parse ip addr output", "error", err)
		return nil
	}

	var result []InterfaceStatus
	for _, i := range ifaces {
		if i.Name == "lo" || strings.HasPrefix(i.Name, "br-") {
			continue
		}

		iface := InterfaceStatus{
			Name: i.Name,
			Up:   i.State == "UP",
			MTU:  i.MTU,
			MAC:  i.MAC,
		}

		for _, addr := range i.AddrInfo {
			if addr.Family == "inet" {
				iface.IP = addr.Local
				iface.Netmask = net.IP(net.CIDRMask(addr.Prefix, 32)).String()
				break
			}
		}

		result = append(result, iface)
	}

	return result
}

func localWiFiStatus(ctx context.Context) []WiFiStatus {
	output, err := exec.CommandContext(ctx, "iw", "dev").Output()
	if err != nil {
		return nil
	}

	var wifiStatus []WiFiStatus

	lines := strings.Split(string(output), "\n")
	var currentDevice string

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Interface ") {
			currentDevice = strings.TrimSpace(strings.TrimPrefix(line, "Interface "))
		}
		if strings.HasPrefix(line, "ssid ") {
			ssid := strings.TrimSpace(strings.TrimPrefix(line, "ssid "))
			wifiStatus = append(wifiStatus, WiFiStatus{
				SSID:    ssid,
				Device:  currentDevice,
				Mode:    "ap",
				Channel: 0,
			})
		}
	}

	return wifiStatus
}

func localDHCPLeases() []DHCPLease {
	leaseFiles := []string{"/tmp/dhcp.leases", "/var/lib/dhcp/dhcpd.leases"}

	var leases []DHCPLease

	for _, leaseFile := range leaseFiles {
		data, err := os.ReadFile(leaseFile)
		if err != nil {
			continue
		}

		lines := strings.Split(string(data), "\n")
		for _, line := range lines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}

			expires := fields[0]
			mac := fields[1]
			ip := fields[2]
			hostname := fields[3]

			leases = append(leases, DHCPLease{
				IP:       ip,
				MAC:      mac,
				Hostname: hostname,
				Expires:  expires,
			})
		}
	}

	return leases
}
