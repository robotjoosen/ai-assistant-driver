package openwrt

import (
	"reflect"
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
