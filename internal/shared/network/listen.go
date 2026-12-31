package network

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// InterfaceAddress describes one bindable address on a local network interface.
type InterfaceAddress struct {
	Interface    string `json:"interface"`
	IP           string `json:"ip"`
	Family       string `json:"family"`
	DefaultRoute bool   `json:"defaultRoute,omitempty"`
	Virtual      bool   `json:"virtual,omitempty"`
	Private      bool   `json:"private,omitempty"`
}

// ListenIP reports whether a server can bind to a local address: loopback,
// wildcard (0.0.0.0 / ::), or any non-link-local unicast IP (including RFC
// 1918, CGNAT/Tailscale 100.64/10, corporate 30.x, and public IPs).
func ListenIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4.Equal(net.IPv4zero) {
			return true
		}
		if ip4[0] == 0 || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() || ip4.Equal(net.IPv4bcast) {
			return false
		}
		return ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsGlobalUnicast()
	}
	if ip.Equal(net.IPv6unspecified) {
		return true
	}
	if ip.IsLinkLocalUnicast() || ip.IsMulticast() {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsGlobalUnicast()
}

// IsLoopbackListen reports whether listen (host:port) binds to a loopback IP.
func IsLoopbackListen(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsWildcardListen reports whether listen (host:port) binds to 0.0.0.0 or ::.
func IsWildcardListen(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

var virtualInterfacePrefixes = []string{
	"lo", "utun", "awdl", "llw", "bridge", "anpi", "ap", "gif", "stf",
	"docker", "br-", "veth", "virbr", "podman", "cni", "flannel",
	"tailscale", "wg", "tun", "tap", "zt", "vmnet", "vboxnet",
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range virtualInterfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func defaultOutboundIPv4() net.IP {
	conn, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return nil
	}
	defer conn.Close()
	if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
		return addr.IP.To4()
	}
	return nil
}

// LocalInterfaces enumerates bindable non-loopback local interface addresses,
// ordered with IPv4 first, default-route physical interfaces ahead of virtual
// tunnels, and IPv6 last.
func LocalInterfaces() []InterfaceAddress {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	def4 := defaultOutboundIPv4()
	var list []InterfaceAddress
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		virtual := isVirtualInterface(iface.Name)
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || !ListenIP(ip) || isBenchmarkFakeIP(ip) {
				continue
			}
			family := "ipv6"
			isDefault := false
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
				family = "ipv4"
				isDefault = def4 != nil && ip4.Equal(def4)
			}
			key := ip.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			list = append(list, InterfaceAddress{
				Interface:    iface.Name,
				IP:           key,
				Family:       family,
				DefaultRoute: isDefault,
				Virtual:      virtual,
				Private:      ip.IsPrivate(),
			})
		}
	}
	sortInterfaceAddresses(list)
	return list
}

func isBenchmarkFakeIP(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 198 && (ip4[1]&0xfe) == 18
}

func sortInterfaceAddresses(list []InterfaceAddress) {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Family != b.Family {
			return a.Family == "ipv4"
		}
		if a.Virtual != b.Virtual {
			return !a.Virtual
		}
		if a.DefaultRoute != b.DefaultRoute {
			return a.DefaultRoute
		}
		if a.Interface != b.Interface {
			return a.Interface < b.Interface
		}
		return a.IP < b.IP
	})
}

// AdvertiseAddress returns a concrete host:port suitable for displaying or
// connecting from another host. Wildcard listeners resolve to the best local IPv4
// address (or loopback when offline).
func AdvertiseAddress(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsUnspecified() {
		return listen
	}
	ipv4Only := ip.To4() != nil
	for _, entry := range LocalInterfaces() {
		if ipv4Only && entry.Family != "ipv4" {
			continue
		}
		return net.JoinHostPort(entry.IP, port)
	}
	if ipv4Only {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort("::1", port)
}

// AdvertiseAddresses returns all reachable host:port addresses for listen in
// preferred order (IPv4 first). Fixed listeners return just themselves.
func AdvertiseAddresses(listen string) []string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return []string{listen}
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsUnspecified() {
		return []string{listen}
	}
	ipv4Only := ip.To4() != nil
	var out []string
	for _, entry := range LocalInterfaces() {
		if ipv4Only && entry.Family != "ipv4" {
			continue
		}
		out = append(out, net.JoinHostPort(entry.IP, port))
	}
	if len(out) == 0 {
		if ipv4Only {
			out = append(out, net.JoinHostPort("127.0.0.1", port))
		} else {
			out = append(out, net.JoinHostPort("::1", port))
		}
	}
	return out
}

// LocalInterfaceIPs returns current non-loopback local interface IPs in
// preferred order.
func LocalInterfaceIPs(ipv4Only bool) []net.IP {
	var out []net.IP
	for _, entry := range LocalInterfaces() {
		if ipv4Only && entry.Family != "ipv4" {
			continue
		}
		if ip := net.ParseIP(entry.IP); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

var localIPCache struct {
	mu      sync.Mutex
	expires time.Time
	ips     map[string]bool
}

// IsLocalInterfaceIP reports whether ip is assigned to any local interface (or
// loopback). Results are cached briefly so HTTP Host checks stay fast while
// adapting to DHCP or Wi-Fi address changes.
func IsLocalInterfaceIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	key := ip.String()
	now := time.Now()
	localIPCache.mu.Lock()
	defer localIPCache.mu.Unlock()
	if now.After(localIPCache.expires) || localIPCache.ips == nil {
		ips := map[string]bool{}
		if addrs, err := net.InterfaceAddrs(); err == nil {
			for _, a := range addrs {
				var addr net.IP
				switch v := a.(type) {
				case *net.IPNet:
					addr = v.IP
				case *net.IPAddr:
					addr = v.IP
				}
				if addr == nil {
					continue
				}
				if a4 := addr.To4(); a4 != nil {
					addr = a4
				}
				ips[addr.String()] = true
			}
		}
		localIPCache.ips = ips
		localIPCache.expires = now.Add(2 * time.Second)
	}
	return localIPCache.ips[key]
}
