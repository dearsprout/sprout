package network

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/net/dns/dnsmessage"
	"io"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func dnsTestName(t *testing.T, host string) dnsmessage.Name {
	t.Helper()
	name, err := dnsmessage.NewName(host)
	if err != nil {
		t.Fatal(err)
	}
	return name
}
func dnsTestQuestion(t *testing.T, kind dnsmessage.Type) dnsmessage.Question {
	return dnsmessage.Question{Name: dnsTestName(t, "article.example.org."), Type: kind, Class: dnsmessage.ClassINET}
}
func dnsTestAddress(t *testing.T, owner dnsmessage.Name, text string) dnsmessage.Resource {
	t.Helper()
	ip := netip.MustParseAddr(text)
	header := dnsmessage.ResourceHeader{Name: owner, Class: dnsmessage.ClassINET, TTL: 60}
	if ip.Is4() {
		header.Type = dnsmessage.TypeA
		return dnsmessage.Resource{Header: header, Body: &dnsmessage.AResource{A: ip.As4()}}
	}
	header.Type = dnsmessage.TypeAAAA
	return dnsmessage.Resource{Header: header, Body: &dnsmessage.AAAAResource{AAAA: ip.As16()}}
}
func dnsTestAlias(t *testing.T, owner, target string) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsTestName(t, owner), Type: dnsmessage.TypeCNAME, Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.CNAMEResource{CNAME: dnsTestName(t, target)}}
}
func dnsTestMessage(t *testing.T, q dnsmessage.Question) dnsmessage.Message {
	ip := "8.8.8.8"
	if q.Type == dnsmessage.TypeAAAA {
		ip = "2606:4700:4700::1111"
	}
	return dnsmessage.Message{Header: dnsmessage.Header{Response: true, RecursionDesired: true, RecursionAvailable: true}, Questions: []dnsmessage.Question{q}, Answers: []dnsmessage.Resource{dnsTestAddress(t, q.Name, ip)}}
}
func dnsTestPack(t *testing.T, m dnsmessage.Message) []byte {
	t.Helper()
	raw, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type dnsTestRoundTrip func(*http.Request) (*http.Response, error)

func (f dnsTestRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type dnsTestBody struct {
	io.Reader
	closed *int
}

func (b dnsTestBody) Close() error { *b.closed++; return nil }

// All traffic terminates in this in-memory transport. There is no delegated
// default transport, actual DNS lookup, socket, proxy setting or credential.
func dnsTestClient(t *testing.T, reply func(int, dnsmessage.Question) (int, string, string, []byte, error)) (*http.Client, *int, *int) {
	t.Helper()
	calls, closed := 0, 0
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	client.Transport = dnsTestRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != cloudflareDNSURL || req.Method != http.MethodPost || req.Header.Get("Accept") != "application/dns-message" || req.Header.Get("Content-Type") != "application/dns-message" || req.Header.Get("Accept-Encoding") != "identity" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected DNS request/credential")
		}
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > 4*time.Second {
			t.Fatal("DNS request lacks bounded context")
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var query dnsmessage.Message
		if query.Unpack(raw) != nil || len(query.Questions) != 1 || query.ID != 0 || query.Response || !query.RecursionDesired || len(query.Answers) != 0 {
			t.Fatal("invalid DNS wire question")
		}
		q := query.Questions[0]
		if q.Name.String() != "article.example.org." || q.Class != dnsmessage.ClassINET {
			t.Fatal("unexpected DNS hostname/class")
		}
		if q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeAAAA {
			t.Fatal("unexpected DNS type")
		}
		status, media, encoding, body, err := reply(calls, q)
		if err != nil {
			return nil, err
		}
		header := http.Header{"Content-Type": []string{media}}
		if encoding != "" {
			header.Set("Content-Encoding", encoding)
		}
		if status == 302 {
			header.Set("Location", "https://other.example.org/dns-query")
		}
		return &http.Response{StatusCode: status, Header: header, Body: dnsTestBody{bytes.NewReader(body), &closed}, Request: req}, nil
	})
	return client, &calls, &closed
}

func TestDOHQuestionAndResponseBinding(t *testing.T) {
	changes := map[string]func(*dnsmessage.Message){
		"wrong_name":           func(m *dnsmessage.Message) { m.Questions[0].Name = dnsTestName(t, "other.example.org.") },
		"wrong_type":           func(m *dnsmessage.Message) { m.Questions[0].Type = dnsmessage.TypeAAAA },
		"wrong_class":          func(m *dnsmessage.Message) { m.Questions[0].Class = dnsmessage.ClassCHAOS },
		"missing_question":     func(m *dnsmessage.Message) { m.Questions = nil },
		"multiple_questions":   func(m *dnsmessage.Message) { m.Questions = append(m.Questions, m.Questions[0]) },
		"request_not_response": func(m *dnsmessage.Message) { m.Response = false },
		"mismatched_id":        func(m *dnsmessage.Message) { m.ID = 12 },
		"opcode":               func(m *dnsmessage.Message) { m.OpCode = 1 },
		"rcode":                func(m *dnsmessage.Message) { m.RCode = dnsmessage.RCodeNameError },
		"truncated":            func(m *dnsmessage.Message) { m.Truncated = true },
		"checking_disabled":    func(m *dnsmessage.Message) { m.CheckingDisabled = true },
		"answer_class":         func(m *dnsmessage.Message) { m.Answers[0].Header.Class = dnsmessage.ClassCHAOS },
		"wrong_family": func(m *dnsmessage.Message) {
			m.Answers[0] = dnsTestAddress(t, m.Questions[0].Name, "2606:4700:4700::1111")
		},
		"answer_bound": func(m *dnsmessage.Message) {
			for len(m.Answers) <= 64 {
				m.Answers = append(m.Answers, m.Answers[0])
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			q := dnsTestQuestion(t, dnsmessage.TypeA)
			m := dnsTestMessage(t, q)
			change(&m)
			if ips, err := dohAddresses(dnsTestPack(t, m), q); err == nil || len(ips) != 0 {
				t.Fatal("unbound/invalid response accepted", ips, err)
			}
		})
	}
	for _, kind := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		q := dnsTestQuestion(t, kind)
		m := dnsTestMessage(t, q)
		m.Questions[0].Name = dnsTestName(t, "ARTICLE.EXAMPLE.ORG.")
		ips, err := dohAddresses(dnsTestPack(t, m), q)
		if err != nil || len(ips) != 1 {
			t.Fatal("case-insensitive bound answer rejected", ips, err)
		}
	}
	q := dnsTestQuestion(t, dnsmessage.TypeA)
	if _, err := dohAddresses([]byte{0, 1, 2}, q); err == nil {
		t.Fatal("malformed DNS wire accepted")
	}
}

func TestDOHCNAMEChainMustBindToQuestion(t *testing.T) {
	cases := map[string][]dnsmessage.Resource{
		"orphan_address":     {dnsTestAddress(t, dnsTestName(t, "unrelated.example.org."), "8.8.8.8")},
		"orphan_alias":       {dnsTestAlias(t, "unrelated.example.org.", "target.example.org."), dnsTestAddress(t, dnsTestName(t, "article.example.org."), "8.8.8.8")},
		"loop":               {dnsTestAlias(t, "article.example.org.", "target.example.org."), dnsTestAlias(t, "target.example.org.", "article.example.org.")},
		"conflicting_alias":  {dnsTestAlias(t, "article.example.org.", "one.example.org."), dnsTestAlias(t, "article.example.org.", "two.example.org.")},
		"private_target":     {dnsTestAlias(t, "article.example.org.", "node.internal.")},
		"alias_with_address": {dnsTestAlias(t, "article.example.org.", "target.example.org."), dnsTestAddress(t, dnsTestName(t, "article.example.org."), "8.8.8.8"), dnsTestAddress(t, dnsTestName(t, "target.example.org."), "1.1.1.1")},
	}
	for name, answers := range cases {
		t.Run(name, func(t *testing.T) {
			q := dnsTestQuestion(t, dnsmessage.TypeA)
			m := dnsTestMessage(t, q)
			m.Answers = answers
			if ips, err := dohAddresses(dnsTestPack(t, m), q); err == nil || len(ips) != 0 {
				t.Fatal("invalid CNAME provenance accepted", ips, err)
			}
		})
	}
	q := dnsTestQuestion(t, dnsmessage.TypeA)
	m := dnsTestMessage(t, q)
	// Wire answer order is not DNS provenance: a terminal answer may precede aliases.
	m.Answers = []dnsmessage.Resource{dnsTestAddress(t, dnsTestName(t, "end.example.org."), "8.8.8.8"), dnsTestAlias(t, "middle.example.org.", "end.example.org."), dnsTestAlias(t, "article.example.org.", "middle.example.org.")}
	ips, err := dohAddresses(dnsTestPack(t, m), q)
	if err != nil || len(ips) != 1 || ips[0].String() != "8.8.8.8" {
		t.Fatal("valid reordered CNAME chain rejected", ips, err)
	}
}

func TestDOHRequiresBothCompleteAddressFamilies(t *testing.T) {
	for _, scenario := range []string{"both", "a_empty", "aaaa_empty", "aaaa_failed", "aaaa_rcode", "both_empty"} {
		t.Run(scenario, func(t *testing.T) {
			client, calls, closed := dnsTestClient(t, func(_ int, q dnsmessage.Question) (int, string, string, []byte, error) {
				m := dnsTestMessage(t, q)
				if q.Type == dnsmessage.TypeAAAA && scenario == "aaaa_failed" {
					return 0, "", "", nil, errors.New("controlled resolver failure")
				}
				if q.Type == dnsmessage.TypeAAAA && scenario == "aaaa_rcode" {
					m.RCode = dnsmessage.RCodeServerFailure
				}
				if scenario == "both_empty" || scenario == "a_empty" && q.Type == dnsmessage.TypeA || scenario == "aaaa_empty" && q.Type == dnsmessage.TypeAAAA {
					m.Answers = nil
				}
				return 200, "application/dns-message", "", dnsTestPack(t, m), nil
			})
			ips, err := dohLookup(t.Context(), "ArTiClE.Example.Org.", client)
			if *calls != 2 {
				t.Fatal("lookup did not request exactly A and AAAA", *calls)
			}
			expectedClosed := 2
			if scenario == "aaaa_failed" {
				expectedClosed = 1
			}
			if *closed != expectedClosed {
				t.Fatal("DNS response body leaked", *closed)
			}
			if scenario == "both" {
				if err != nil || len(ips) != 2 {
					t.Fatal("lost dual stack result", ips, err)
				}
			} else if scenario == "a_empty" {
				if err != nil || len(ips) != 1 || !ips[0].Is6() {
					t.Fatal("valid IPv6-only source rejected", ips, err)
				}
			} else if scenario == "aaaa_empty" {
				if err != nil || len(ips) != 1 || !ips[0].Is4() {
					t.Fatal("valid IPv4-only source rejected", ips, err)
				}
			} else if err == nil || len(ips) != 0 {
				t.Fatal("partial/failed family escaped", ips, err)
			}
		})
	}
}

func TestDOHHTTPBoundsRedirectMediaAndCancellation(t *testing.T) {
	for _, scenario := range []string{"redirect", "media", "compressed", "oversized", "malformed", "status"} {
		t.Run(scenario, func(t *testing.T) {
			client, calls, closed := dnsTestClient(t, func(_ int, q dnsmessage.Question) (int, string, string, []byte, error) {
				status, media, encoding, raw := 200, "application/dns-message", "", dnsTestPack(t, dnsTestMessage(t, q))
				switch scenario {
				case "redirect":
					status = 302
				case "status":
					status = 503
				case "media":
					media = "application/json"
				case "compressed":
					encoding = "gzip"
				case "oversized":
					raw = make([]byte, (64<<10)+1)
				case "malformed":
					raw = []byte("not DNS")
				}
				return status, media, encoding, raw, nil
			})
			ips, err := dohLookup(t.Context(), "article.example.org", client)
			if err == nil || len(ips) != 0 || *calls != 1 || *closed != 1 {
				t.Fatal("unsafe HTTP response retried/accepted/leaked", ips, err, *calls, *closed)
			}
			if scenario == "oversized" && !errors.Is(err, publicwebcontract.ErrLimited) {
				t.Fatal("oversize lost limit classification", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	client := &http.Client{Transport: dnsTestRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		cancel()
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}
	if ips, err := dohLookup(ctx, "article.example.org", client); err == nil || len(ips) != 0 || calls != 1 || ctx.Err() != context.Canceled {
		t.Fatal("cancellation did not stop before second family", ips, err, calls)
	}
	deadlineCtx, deadlineCancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer deadlineCancel()
	wantDeadline, _ := deadlineCtx.Deadline()
	calls = 0
	client.Transport = dnsTestRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if got, ok := req.Context().Deadline(); !ok || !got.Equal(wantDeadline) {
			t.Fatal("DNS lookup extended the caller deadline")
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	if ips, err := dohLookup(deadlineCtx, "article.example.org", client); err == nil || len(ips) != 0 || calls != 1 || deadlineCtx.Err() != context.DeadlineExceeded {
		t.Fatal("deadline did not terminate lookup", ips, err, calls)
	}
}
