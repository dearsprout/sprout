package network

import (
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// InstallTransport uses the process proxy for release assets. Direct hops
// retain the instance's public address checks, including after redirects.
func (r *Route) InstallTransport() http.RoundTripper {
	env := httpproxy.FromEnvironment()
	if env.HTTPSProxy == "" {
		env.HTTPSProxy = env.HTTPProxy
	}
	base := &http.Transport{ForceAttemptHTTP2: true, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second}
	direct := base.Clone()
	direct.DialContext = r.DialContext
	return installTransport{direct, base, env.ProxyFunc()}
}

type installTransport struct {
	direct, proxy *http.Transport
	route         func(*url.URL) (*url.URL, error)
}

func (t installTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := t.route(req.URL)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return t.direct.RoundTrip(req)
	}
	via := t.proxy.Clone()
	via.Proxy = http.ProxyURL(u)
	return via.RoundTrip(req)
}
