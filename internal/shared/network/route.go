package network

import (
	"context"
	"net"
	"net/http"
	"net/url"
)

// Route is the process-wide outbound policy injected by the host.
type Route interface {
	ValidateHost(context.Context, string) error
	DialContext(context.Context, string, string) (net.Conn, error)
	EndpointTransport(*url.URL) *http.Transport
}
