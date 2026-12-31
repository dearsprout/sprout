package network

import (
	"net"
	"testing"
)

func TestListenIP(t *testing.T) {
	allow := []string{
		"127.0.0.1", "::1",
		"0.0.0.0", "::",
		"192.168.1.6", "10.0.0.5", "172.16.0.9",
		"100.64.0.1",   // CGNAT / Tailscale
		"30.12.34.56",  // Corporate non-RFC1918 intranet
		"203.0.113.10", // Public IPv4
		"fd12:3456:789a::1",
		"2001:db8::1",
	}
	for _, raw := range allow {
		if !ListenIP(net.ParseIP(raw)) {
			t.Errorf("ListenIP(%s) = false, want true", raw)
		}
	}
	reject := []string{
		"0.1.2.3",
		"169.254.1.2",
		"224.0.0.1",
		"255.255.255.255",
		"fe80::1",
		"ff02::1",
	}
	for _, raw := range reject {
		if ListenIP(net.ParseIP(raw)) {
			t.Errorf("ListenIP(%s) = true, want false", raw)
		}
	}
	if ListenIP(nil) {
		t.Error("ListenIP(nil) = true, want false")
	}
}

func TestSortInterfaceAddressesPrefersIPv4AndDefaultPhysical(t *testing.T) {
	list := []InterfaceAddress{
		{Interface: "utun4", IP: "fd00::1", Family: "ipv6", Virtual: true, Private: true},
		{Interface: "utun4", IP: "100.64.0.1", Family: "ipv4", DefaultRoute: true, Virtual: true},
		{Interface: "docker0", IP: "172.17.0.1", Family: "ipv4", Virtual: true, Private: true},
		{Interface: "en1", IP: "30.1.2.3", Family: "ipv4", DefaultRoute: false, Virtual: false},
		{Interface: "en0", IP: "30.9.8.7", Family: "ipv4", DefaultRoute: true, Virtual: false},
		{Interface: "en0", IP: "2408::1", Family: "ipv6", Virtual: false},
	}
	sortInterfaceAddresses(list)
	want := []string{"30.9.8.7", "30.1.2.3", "100.64.0.1", "172.17.0.1", "2408::1", "fd00::1"}
	for i, w := range want {
		if list[i].IP != w {
			t.Fatalf("order[%d] = %s, want %s (full: %+v)", i, list[i].IP, w, list)
		}
	}
}
