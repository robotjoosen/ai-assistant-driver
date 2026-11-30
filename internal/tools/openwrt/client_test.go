package openwrt

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"
)

// ipAddrSample is the shape of `ip -j addr show` on a Raspberry Pi: a loopback, a wired link
// with an IPv4 and an IPv6 address, and a wireless link that is down.
const ipAddrSample = `[
 {"ifindex":1,"ifname":"lo","flags":["LOOPBACK","UP","LOWER_UP"],"mtu":65536,"qdisc":"noqueue",
  "operstate":"UNKNOWN","group":"default","txqlen":1000,"link_type":"loopback",
  "address":"00:00:00:00:00:00","broadcast":"00:00:00:00:00:00","addr_info":[
   {"family":"inet","local":"127.0.0.1","prefixlen":8,"scope":"host","label":"lo",
    "valid_life_time":4294967295,"preferred_life_time":4294967295},
   {"family":"inet6","local":"::1","prefixlen":128,"scope":"host",
    "valid_life_time":4294967295,"preferred_life_time":4294967295}]},
 {"ifindex":2,"ifname":"eth0","flags":["BROADCAST","MULTICAST","UP","LOWER_UP"],"mtu":1500,
  "qdisc":"mq","operstate":"UP","group":"default","txqlen":1000,"link_type":"ether",
  "address":"d8:3a:dd:12:34:56","broadcast":"ff:ff:ff:ff:ff:ff","addr_info":[
   {"family":"inet6","local":"fe80::1","prefixlen":64,"scope":"link",
    "valid_life_time":4294967295,"preferred_life_time":4294967295},
   {"family":"inet","local":"192.168.1.20","prefixlen":24,"broadcast":"192.168.1.255",
    "scope":"global","dynamic":true,"label":"eth0","valid_life_time":80000,
    "preferred_life_time":80000}]},
 {"ifindex":3,"ifname":"wlan0","flags":["NO-CARRIER","BROADCAST","MULTICAST","UP"],"mtu":1500,
  "qdisc":"pfifo_fast","operstate":"DOWN","group":"default","txqlen":1000,"link_type":"ether",
  "address":"d8:3a:dd:12:34:57","broadcast":"ff:ff:ff:ff:ff:ff","addr_info":[]}
]`

func TestParseARP(t *testing.T) {
	const header = "IP address       HW type     Flags       HW address            Mask     Device\n"

	// The fake resolver knows one name, so the test never queries real DNS.
	lookup := func(_ context.Context, ip string) ([]string, error) {
		if ip == "192.0.2.9" {
			return []string{"speaker.lan."}, nil
		}

		return nil, &net.DNSError{Err: "no such host", Name: ip, IsNotFound: true}
	}

	tests := []struct {
		name  string
		table string
		want  []Device
	}{
		{
			name:  "address_without_ptr_record",
			table: header + "192.0.2.7        0x1         0x2         d8:3a:dd:00:00:07     *        eth0\n",
			want:  []Device{{IP: "192.0.2.7", MAC: "d8:3a:dd:00:00:07", Interface: "eth0"}},
		},
		{
			name:  "hostname_without_trailing_dot",
			table: header + "192.0.2.9        0x1         0x2         d8:3a:dd:00:00:09     *        wlan0\n",
			want: []Device{
				{IP: "192.0.2.9", MAC: "d8:3a:dd:00:00:09", Hostname: "speaker.lan", Interface: "wlan0"},
			},
		},
		{
			name:  "incomplete_entry_is_skipped",
			table: header + "192.0.2.8        0x1         0x0         00:00:00:00:00:00     *        eth0\n",
			want:  nil,
		},
		{name: "header_only", table: header, want: nil},
		{name: "empty", table: "", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseARP(context.Background(), strings.NewReader(tt.table), lookup)
			if err != nil {
				t.Fatalf("parseARP() error = %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseARP() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseNetDev(t *testing.T) {
	const header = "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	const sample = header +
		"    lo:    1000      10    0    0    0     0          0         0     1000      10    0    0    0     0       0          0\n" +
		"  eth0: 5000000    4000    1    0    0     0          0         0   300000    2000    2    0    0     0       0          0\n"

	tests := []struct {
		name string
		data string
		want []TrafficStats
	}{
		{name: "empty_file", data: "", want: nil},
		{
			name: "wide_counter_touches_colon",
			data: header + " wlan0:123456789 5 0 0 0 0 0 0 7 3 0 0 0 0 0 0\n",
			want: []TrafficStats{{Interface: "wlan0", RxBytes: 123456789, RxPackets: 5, TxBytes: 7, TxPackets: 3}},
		},
		{
			name: "skips_loopback",
			data: sample,
			want: []TrafficStats{{
				Interface: "eth0", RxBytes: 5000000, RxPackets: 4000, RxErrors: 1,
				TxBytes: 300000, TxPackets: 2000, TxErrors: 2,
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseNetDev(strings.NewReader(tt.data))
			if err != nil {
				t.Fatalf("parseNetDev() error = %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseNetDev() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseIPAddr_ReadsRealKeys(t *testing.T) {
	want := []InterfaceStatus{
		{Name: "eth0", IP: "192.168.1.20", Netmask: "255.255.255.0", Up: true, MTU: 1500, MAC: "d8:3a:dd:12:34:56"},
		{Name: "wlan0", Up: false, MTU: 1500, MAC: "d8:3a:dd:12:34:57"},
	}

	got := parseIPAddr([]byte(ipAddrSample))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseIPAddr() =\n%+v\nwant\n%+v", got, want)
	}
}
