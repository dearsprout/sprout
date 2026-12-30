package network

import "net"

// ListenIP reports whether a server can bind to a specific local address.
func ListenIP(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}
