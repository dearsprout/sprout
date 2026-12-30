package network

import "errors"

var (
	ErrBlocked        = errors.New("destination or action blocked")
	ErrAddressBlocked = errors.New("destination address blocked")
	ErrTLS            = errors.New("outbound TLS handshake failed")
	ErrDNS            = errors.New("destination DNS unavailable")
	ErrProxy          = errors.New("configured outbound proxy unavailable")
)
