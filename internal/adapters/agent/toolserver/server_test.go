package toolserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type fixture struct{ calls atomic.Int32 }

func (h *fixture) List() []external.Definition {
	var d external.Definition
	d.Name = "info.load"
	d.Parameters = json.RawMessage(`{"type":"object"}`)
	d.ReadOnly, d.Idempotent = true, true
	other := d
	other.Name = "info__load"
	return []external.Definition{d, other}
}
func (h *fixture) Call(_ context.Context, name string, args json.RawMessage) (external.ToolResult, error) {
	h.calls.Add(1)
	v := external.ToolResult{Text: name + string(args)}
	v.Images = append(v.Images, llm.Image{MediaType: "image/png", Data: []byte("pixel")})
	return v, nil
}
func open(t *testing.T, h *fixture) external.ToolListener {
	t.Helper()
	s, err := (Server{}).Open(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

const listRequest = `{"jsonrpc":"2.0","id":"one","method":"tools/list"}`

func send(t *testing.T, ep external.Endpoint, host, origin, body string, want int) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "POST", ep.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+ep.Token)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if origin != "" {
		r.Header.Add("Origin", origin)
	}
	if host != "" {
		r.Host = host
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		if want == 0 {
			return ""
		}
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("HTTP %d, expected %d", res.StatusCode, want)
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func TestLoopbackIsolation(t *testing.T) {
	h := &fixture{}
	a, b := open(t, h), open(t, h)
	ep := a.Endpoint()
	if ep.Token == b.Endpoint().Token || !strings.HasPrefix(ep.URL, "http://127.0.0.1:") {
		t.Fatal("endpoint isolation")
	}
	for _, tok := range []string{"", "bad", b.Endpoint().Token} {
		send(t, external.Endpoint{URL: ep.URL, Token: tok}, "", "", listRequest, 401)
	}
	send(t, ep, "example.org", "", listRequest, 403)
	send(t, ep, "", "https://example.org", listRequest, 403)
	send(t, ep, "", "null", listRequest, 403)
	send(t, ep, "", "", strings.Repeat("x", maxBody+1), 413)
	got := send(t, ep, "", "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"private"}}`, 200)
	if !strings.Contains(got, "-32602") || h.calls.Load() != 0 {
		t.Fatal("unknown tool reached host")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	send(t, ep, "", "", listRequest, 0)
	send(t, b.Endpoint(), "", "", listRequest, 200)
}
func TestStaticListAndImages(t *testing.T) {
	h := &fixture{}
	ep := open(t, h).Endpoint()
	got := send(t, ep, "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, 200)
	if strings.Contains(got, "listChanged") || !strings.Contains(got, "2025-06-18") {
		t.Fatal(got)
	}
	send(t, ep, "", "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	got = send(t, ep, "", "", listRequest, 200)
	for _, part := range []string{`"name":"info__load"`, `"inputSchema":{"type":"object"}`, `"readOnlyHint":true`, `"idempotentHint":true`, `"destructiveHint":false`, `"openWorldHint":false`} {
		if !strings.Contains(got, part) {
			t.Fatal(got)
		}
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", ep.URL, nil)
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed || res.Header.Get("Allow") != "POST" {
		t.Fatal("unexpected notification stream")
	}
	before := got
	const call = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"info__load"}}`
	got = send(t, ep, "", "", call, 200)
	if !strings.Contains(got, "info.load{}") || !strings.Contains(got, `"data":"cGl4ZWw="`) || !strings.Contains(got, `"mimeType":"image/png"`) {
		t.Fatal(got)
	}
	if send(t, ep, "", "", listRequest, 200) != before {
		t.Fatal("tool catalog changed")
	}
	if !strings.Contains(before, wire("info__load")) || wire("info__load") == wire("info.load") {
		t.Fatal("wire collision")
	}
	if send(t, ep, "", "", call, 200) != got || h.calls.Load() != 1 {
		t.Fatal("duplicate executed")
	}
	if !strings.Contains(send(t, ep, "", "", strings.Replace(call, "info__load", wire("info__load"), 1), 200), "-32602") {
		t.Fatal("id reused for changed operation")
	}
}
func TestRequestLimit(t *testing.T) {
	s := open(t, &fixture{}).(*service)
	for range cap(s.slots) {
		s.slots <- struct{}{}
	}
	send(t, s.Endpoint(), "", "", listRequest, 429)
}

func TestResourcesPointToTools(t *testing.T) {
	ep := open(t, new(fixture)).Endpoint()
	ask := func(method, params string) string {
		return send(t, ep, "", "", `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`, 200)
	}
	if got := ask("initialize", `{"protocolVersion":"2025-11-25"}`); !strings.Contains(got, `"resources":{}`) {
		t.Fatal(got)
	}
	for _, got := range []string{ask("resources/list", "{}"), ask("resources/read", `{"uri":"sprout://tools"}`)} {
		if !strings.Contains(got, "请直接调用") || strings.Contains(got, "tool__load") {
			t.Fatal(got)
		}
	}
	if got := ask("resources/templates/list", "{}"); !strings.Contains(got, `"resourceTemplates":[]`) {
		t.Fatal(got)
	}
	if got := ask("resources/read", `{"uri":"file:///etc/passwd"}`); !strings.Contains(got, "Invalid params") {
		t.Fatal(got)
	}
	var load external.Definition
	load.Name = "tool.load"
	for _, name := range []string{wire(load.Name), wire("tool.call")} {
		if text := guide([]external.Definition{load})["description"].(string); !strings.Contains(text, "mcp__sprout__"+name) {
			t.Fatal(text)
		}
	}
}
