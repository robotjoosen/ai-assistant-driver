package openwrt

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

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
func connectedClients() ([]Device, error) {
	arpFile, err := os.Open("/proc/net/arp")
	if err != nil {
		return nil, fmt.Errorf("failed to open /proc/net/arp: %w", err)
	}
	defer arpFile.Close()

	return parseARP(arpFile), nil
}

func parseARP(r io.Reader) []Device {
	var devices []Device

	data, _ := io.ReadAll(r)

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		return devices
	}

	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}

		ip := fields[0]
		mac := fields[3]

		if mac == "00:00:00:00:00:00" || mac == "" {
			continue
		}

		hostname, _ := net.LookupAddr(ip)

		devices = append(devices, Device{
			IP:       ip,
			MAC:      mac,
			Hostname: strings.TrimSuffix(hostname[0], "."),
		})
	}

	return devices
}

// networkStatus reports this host's interfaces, traffic, WiFi and DHCP leases.
func networkStatus() *NetworkStatus {
	return &NetworkStatus{
		Interfaces: localInterfaces(),
		Traffic:    trafficStats(),
		WiFi:       localWiFiStatus(),
		DHCPLeases: localDHCPLeases(),
	}
}

func trafficStats() []TrafficStats {
	var stats []TrafficStats

	procNetDev, err := os.Open("/proc/net/dev")
	if err != nil {
		slog.Debug("failed to open /proc/net/dev", "error", err)
		return stats
	}
	defer procNetDev.Close()

	data, _ := io.ReadAll(procNetDev)
	lines := strings.Split(string(data), "\n")

	for _, line := range lines[2:] {
		fields := strings.Fields(line)
		if len(fields) < 17 {
			continue
		}

		name := strings.TrimSuffix(fields[0], ":")

		if name == "lo" || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "docker") {
			continue
		}

		rxBytes, _ := strconv.ParseUint(fields[1], 10, 64)
		rxPackets, _ := strconv.ParseUint(fields[2], 10, 64)
		rxErrors, _ := strconv.ParseUint(fields[3], 10, 64)
		txBytes, _ := strconv.ParseUint(fields[9], 10, 64)
		txPackets, _ := strconv.ParseUint(fields[10], 10, 64)
		txErrors, _ := strconv.ParseUint(fields[11], 10, 64)

		stats = append(stats, TrafficStats{
			Interface: name,
			RxBytes:   rxBytes,
			TxBytes:   txBytes,
			RxPackets: rxPackets,
			TxPackets: txPackets,
			RxErrors:  rxErrors,
			TxErrors:  txErrors,
		})
	}

	return stats
}

func localInterfaces() []InterfaceStatus {
	output, err := exec.Command("ip", "-j", "addr", "show").Output()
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

func localWiFiStatus() []WiFiStatus {
	output, err := exec.Command("iw", "dev").Output()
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
