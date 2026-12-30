package publicweb

import (
	addresscheck "github.com/dearsprout/sprout/internal/shared/network"

	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	"context"
	"errors"

	"net"
	"net/netip"
	"strings"
	"time"
)

func publicAddress(ip netip.Addr) bool { return addresscheck.PublicAddress(ip) }

type networkState struct {
	screen     func(context.Context, string, map[string]string) error
	route      addresscheck.Route
	lookup     func(context.Context, string, string) ([]netip.Addr, error)
	interfaces func() ([]net.Addr, error)
	dial       func(context.Context, string, string) (net.Conn, error)
}

func defaultNetwork() networkState {
	return networkState{lookup: net.DefaultResolver.LookupNetIP, interfaces: net.InterfaceAddrs, dial: (&net.Dialer{Timeout: 4 * time.Second}).DialContext}
}
func (n networkState) addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	if !publicwebcontract.ValidHostname(host) {
		return nil, publicwebcontract.ErrBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addresses, err := n.lookup(ctx, "ip", strings.TrimSuffix(strings.ToLower(host), ".")+".")
	if err != nil || len(addresses) == 0 {
		return nil, publicwebcontract.ErrUnavailable
	}
	if len(addresses) > 32 {
		return nil, publicwebcontract.ErrLimited
	}
	local, err := n.interfaces()
	if err != nil {
		return nil, publicwebcontract.ErrUnavailable
	}
	for _, ip := range addresses {
		if !publicAddress(ip) {
			return nil, publicwebcontract.ErrBlocked
		}
		for _, iface := range local {
			text, _, _ := strings.Cut(iface.String(), "/")
			own, err := netip.ParseAddr(text)
			if err == nil && ip.Unmap() == own.Unmap() {
				return nil, publicwebcontract.ErrBlocked
			}
		}
	}
	return addresses, nil
}
func (n networkState) dialContext(ctx context.Context, _, address string) (net.Conn, error) {
	if n.route != nil {
		conn, err := n.route.DialContext(ctx, "tcp", address)
		if errors.Is(err, addresscheck.ErrAddressBlocked) {
			err = errors.Join(publicwebcontract.ErrBlocked, err)
		}
		return conn, err
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "80" && port != "443" {
		return nil, publicwebcontract.ErrBlocked
	}
	addresses, err := n.addresses(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		conn, err := n.dial(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, publicwebcontract.ErrUnavailable
}
