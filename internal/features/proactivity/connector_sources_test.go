package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"

	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func sourceAuth() connectorcontract.SyncAuthorization {
	d := strings.Repeat("a", 64)
	return connectorcontract.SyncAuthorization{ConnectorID: "fixture", AccountID: "account", Generation: 1, Plan: d, MethodID: "events.list", PermissionRevision: d, ScopeDigest: d, PolicyDigest: d}
}
func TestConnectorSourceStableProjection(t *testing.T) {
	now := time.Now().UTC()
	a := sourceAuth()
	makeSource := func(body string, at time.Time) proactivitydata.ConnectorSource {
		t.Helper()
		s, e := proactivitydata.NewConnectorSource("session", 1, a, "observation", json.RawMessage(body), at, at.Add(time.Hour))
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	first := makeSource(`{"z":1,"a":"正文"}`, now)
	again := makeSource(`{ "a":"正文", "z":1 }`, now.Add(time.Minute))
	if first.ID != again.ID {
		t.Fatal("renewal or JSON formatting changed identity")
	}
	for _, mutate := range []func(*proactivitydata.ConnectorSource){func(s *proactivitydata.ConnectorSource) { s.SessionID = "other" }, func(s *proactivitydata.ConnectorSource) { s.Epoch++ }, func(s *proactivitydata.ConnectorSource) { s.Excerpt = json.RawMessage(`{"a":"forged"}`) }, func(s *proactivitydata.ConnectorSource) { s.ContentDigest = strings.Repeat("b", 64) }, func(s *proactivitydata.ConnectorSource) { s.Authorization.Generation++ }} {
		s := first
		mutate(&s)
		if s.Valid(now) {
			t.Fatal("tampered source accepted")
		}
	}
	if first.Valid(now.Add(time.Hour)) {
		t.Fatal("expired source accepted")
	}
	long := `{"text":"` + strings.Repeat("中文😀", 1500) + `"}`
	s := makeSource(long, now)
	if !s.Truncated || len(s.Excerpt) > 8192 || !utf8.Valid(s.Excerpt) || !json.Valid(s.Excerpt) || !s.Valid(now) {
		t.Fatal("invalid bounded projection")
	}
	changed := makeSource(strings.Replace(long, `"}`, `尾"}`, 1), now)
	if changed.ID == s.ID {
		t.Fatal("truncated tail changed without new identity")
	}
}
