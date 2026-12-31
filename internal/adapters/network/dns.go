package network

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

import (
	"bytes"
	"context"
	"golang.org/x/net/dns/dnsmessage"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const cloudflareDNSURL = "https://cloudflare-dns.com/dns-query"
const cloudflareDNSAddress = "1.1.1.1:443"

// Short-lived reuse saves a TLS handshake for each family and redirect hop.
//
// A literal bootstrap address avoids the synthetic system answer for the
// resolver itself. HTTP still verifies cloudflare-dns.com with normal TLS.
var cloudflareClient = &http.Client{
	Transport: &http.Transport{Proxy: nil, IdleConnTimeout: 15 * time.Second, MaxIdleConnsPerHost: 4, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != "cloudflare-dns.com:443" {
				return nil, publicwebcontract.ErrBlocked
			}
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, cloudflareDNSAddress)
		},
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func cloudflareLookup(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if network != "ip" || !publicwebcontract.ValidHostname(host) {
		return nil, publicwebcontract.ErrBlocked
	}
	return dohLookup(ctx, host, cloudflareClient)
}
func dohLookup(ctx context.Context, host string, client *http.Client) ([]netip.Addr, error) {
	if !publicwebcontract.ValidHostname(host) {
		return nil, publicwebcontract.ErrBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	name, err := dnsmessage.NewName(strings.ToLower(strings.TrimSuffix(host, ".")) + ".")
	if err != nil {
		return nil, publicwebcontract.ErrBlocked
	}
	var addresses []netip.Addr
	// Require both complete responses. A mixed private/public answer, including
	// one family hidden by a partial lookup error, cannot enter the dialer.
	for _, kind := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		request := dnsmessage.Message{Header: dnsmessage.Header{RecursionDesired: true}, Questions: []dnsmessage.Question{{Name: name, Type: kind, Class: dnsmessage.ClassINET}}}
		body, err := request.Pack()
		if err != nil {
			return nil, publicwebcontract.ErrUnavailable
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloudflareDNSURL, bytes.NewReader(body))
		if err != nil {
			return nil, publicwebcontract.ErrUnavailable
		}
		req.Header.Set("Accept", "application/dns-message")
		req.Header.Set("Content-Type", "application/dns-message")
		req.Header.Set("Accept-Encoding", "identity")
		response, err := client.Do(req)
		if err != nil {
			return nil, publicwebcontract.ErrUnavailable
		}
		media, _, mediaErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if response.StatusCode != http.StatusOK || mediaErr != nil || media != "application/dns-message" || response.Header.Get("Content-Encoding") != "" {
			response.Body.Close()
			return nil, publicwebcontract.ErrUnavailable
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
		response.Body.Close()
		if readErr != nil {
			return nil, publicwebcontract.ErrUnavailable
		}
		if len(raw) > 64<<10 {
			return nil, publicwebcontract.ErrLimited
		}
		found, err := dohAddresses(raw, request.Questions[0])
		if err != nil {
			return nil, err
		}
		addresses = append(addresses, found...)
	}
	if len(addresses) == 0 {
		return nil, publicwebcontract.ErrUnavailable
	}
	return addresses, nil
}
func dohAddresses(raw []byte, question dnsmessage.Question) ([]netip.Addr, error) {
	var response dnsmessage.Message
	if response.Unpack(raw) != nil || !response.Response || response.ID != 0 || response.OpCode != 0 || response.Truncated || response.RCode != dnsmessage.RCodeSuccess || response.CheckingDisabled || len(response.Questions) != 1 || len(response.Answers) > 64 {
		return nil, publicwebcontract.ErrUnavailable
	}
	actual := response.Questions[0]
	canonical := func(n dnsmessage.Name) string { return strings.ToLower(n.String()) }
	if canonical(actual.Name) != canonical(question.Name) || actual.Type != question.Type || actual.Class != question.Class {
		return nil, publicwebcontract.ErrUnavailable
	}
	aliases := map[string]string{}
	for _, rr := range response.Answers {
		if rr.Header.Class != dnsmessage.ClassINET {
			return nil, publicwebcontract.ErrUnavailable
		}
		if alias, ok := rr.Body.(*dnsmessage.CNAMEResource); ok {
			owner, target := canonical(rr.Header.Name), canonical(alias.CNAME)
			if !publicwebcontract.ValidHostname(target) {
				return nil, publicwebcontract.ErrBlocked
			}
			if prior, exists := aliases[owner]; exists && prior != target {
				return nil, publicwebcontract.ErrUnavailable
			}
			aliases[owner] = target
		}
	}
	reachable := map[string]bool{}
	current := canonical(question.Name)
	for {
		if reachable[current] || len(reachable) >= 16 {
			return nil, publicwebcontract.ErrUnavailable
		}
		reachable[current] = true
		next, ok := aliases[current]
		if !ok {
			break
		}
		current = next
	}
	var result []netip.Addr
	for _, rr := range response.Answers {
		if !reachable[canonical(rr.Header.Name)] {
			return nil, publicwebcontract.ErrUnavailable
		}
		switch value := rr.Body.(type) {
		case *dnsmessage.AResource:
			if _, alias := aliases[canonical(rr.Header.Name)]; alias {
				return nil, publicwebcontract.ErrUnavailable
			}
			if question.Type != dnsmessage.TypeA {
				return nil, publicwebcontract.ErrUnavailable
			}
			result = append(result, netip.AddrFrom4(value.A))
		case *dnsmessage.AAAAResource:
			if _, alias := aliases[canonical(rr.Header.Name)]; alias {
				return nil, publicwebcontract.ErrUnavailable
			}
			if question.Type != dnsmessage.TypeAAAA {
				return nil, publicwebcontract.ErrUnavailable
			}
			result = append(result, netip.AddrFrom16(value.AAAA))
		}
	}
	return result, nil
}
