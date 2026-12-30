package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
)

func TestServerVersionNegotiation(t *testing.T) {
	const version = "1.2.3"
	api := Protect(accessListen, accessFixture(), New(nil, Config{ListenAddress: accessListen, Version: version}))
	req := func(client string) *http.Request {
		r := forwardedRequest("GET", "/api/v1/server", nil)
		if client != "" {
			r.Header.Set("Sprout-Client", client)
		}
		return r
	}
	for _, header := range []string{"", "ios/225", "macos/4", "ios/x", "ios/225/untrusted", "future/2"} {
		r := req(header)
		if (clientBuild(r) != "") != (header == "ios/225" || header == "macos/4") {
			t.Fatalf("client %q", header)
		}
		w := checkAccess(t, api, r, 401)
		if strings.Contains(w.Body.String(), version) || !strings.Contains(w.Body.String(), `"code":"unauthorized"`) {
			t.Fatal("unexpected unauthenticated response")
		}
		r = req(header)
		r.Header.Set("Authorization", "Bearer "+testBearer)
		w = checkAccess(t, api, r, 200)
		if strings.TrimSpace(w.Body.String()) != `{"version":"1.2.3","apiVersion":1,"minClients":{"ios":235,"macos":3}}` || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Body)
		}
	}
	r := req("ios/225")
	r.Header.Set("Authorization", "Bearer "+testBearer)
	r.Header.Set("Origin", "https://other.test")
	checkAccess(t, api, r, 403)
}

func TestRouteErrors(t *testing.T) {
	api := New(nil, Config{})
	for _, tc := range []struct {
		method, path, code string
		status             int
	}{
		{"GET", "/api/identity", "not_found", 404},
		{"GET", "/api/gadget/identity/events", "not_found", 404},
		{"POST", "/api/bootstrap/reset", "not_found", 404},
		{"POST", "/api/v1/server", "method_not_allowed", 405},
	} {
		w := checkAccess(t, api, httptest.NewRequest(tc.method, "http://localhost"+tc.path, nil), tc.status)
		var err HTTPError
		if json.Unmarshal(w.Body.Bytes(), &err) != nil || err.Code != tc.code || err.Error == "" || err.Error == err.Code {
			t.Fatal(tc.path, w.Body)
		}
		if tc.status == 405 && !strings.Contains(w.Header().Get("Allow"), "GET") {
			t.Fatal("lost Allow header")
		}
	}
}

func TestWireListSemantics(t *testing.T) {
	values := []modelsettings.RuntimeModel{{}, {Thinking: []string{}}}
	body := struct {
		Models []modelsettings.RuntimeModel `json:"models"`
		Rows   []struct {
			Items []int `json:"items"`
		} `json:"rows"`
		Data json.RawMessage `json:"data"`
	}{Models: values, Data: json.RawMessage(`{"payload":null}`)}
	body.Rows = append(body.Rows, struct {
		Items []int `json:"items"`
	}{})
	w := httptest.NewRecorder()
	writeJSON(w, 200, &body)
	for _, fragment := range []string{`"items":[]`, `"thinking":null`, `"thinking":[]`, `"payload":null`} {
		if !strings.Contains(w.Body.String(), fragment) {
			t.Fatal(w.Body)
		}
	}
	if body.Rows[0].Items != nil {
		t.Fatal("changed shared snapshot")
	}
}

type entryStore struct{ goalPort }

func (entryStore) GoalEntries(_ context.Context, _, _ string, before *goalsdata.Cursor) ([]goalsdata.Entry, error) {
	instant := time.Unix(123, 0).UTC()
	entries := []goalsdata.Entry{{ID: "b", At: instant}, {ID: "a", At: instant}}
	if before != nil {
		if before.ID != "b" || !before.At.Equal(instant) {
			return nil, context.DeadlineExceeded
		}
		entries = entries[1:]
	}
	return entries, nil
}

func TestGoalCursorRoundTrip(t *testing.T) {
	mux := http.NewServeMux()
	(&goalRoutes{store: entryStore{}}).register(mux)
	const route = "/api/v1/sessions/s/goals/g/entries?limit=1"
	cursor := ""
	for _, want := range []string{"b", "a"} {
		w := checkAccess(t, mux, httptest.NewRequest("GET", route+"&cursor="+url.QueryEscape(cursor), nil), 200)
		var page struct {
			Entries    []goalEntry
			NextCursor string
		}
		if json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Entries) != 1 || page.Entries[0].ID != want || page.Entries[0].At.IsZero() || strings.Contains(w.Body.String(), "nextCursor") != (want == "b") {
			t.Fatal(w.Body)
		}
		cursor = page.NextCursor
	}
	checkAccess(t, mux, httptest.NewRequest("GET", route+"&cursor=broken", nil), 400)
}

func TestFilePageRoundTrip(t *testing.T) {
	h := newFSHarness(t)
	if err := os.Mkdir(h.root+"/pages", 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"a", "b"} {
		h.post("write", map[string]string{"path": "pages/" + file, "text": "test"}, 200)
	}
	q := map[string]any{"path": "pages", "limit": 1}
	for _, want := range []string{"a", "b"} {
		raw := h.post("list", q, 200)
		var page FilePage
		if json.Unmarshal(raw, &page) != nil || len(page.Entries) != 1 || page.Entries[0].Name != want || strings.Contains(string(raw), "nextCursor") != (want == "a") || strings.Contains(string(raw), `"total"`) {
			t.Fatal(string(raw))
		}
		q["cursor"] = page.NextCursor
	}
	q["cursor"] = "invalid"
	h.post("list", q, 400)
}

func TestActivityInvalidationFrame(t *testing.T) {
	page := activityUpdates([]activitydata.Update{{Kind: "activity.updated", Delta: &activitydata.Delta{Refresh: true}}})
	raw, err := json.Marshal(page[0])
	if err != nil || !strings.Contains(string(raw), `"code":"activity_refresh_required"`) || page[0].Error == "" || !strings.Contains(string(raw), `"actionsUpdate":[]`) {
		t.Fatal(string(raw), err)
	}
}

func TestPublicErrorCodes(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/tech/api/http-sse.md")
	documented := !os.IsNotExist(err) // The public repository has no docs.
	if documented && err != nil {
		t.Fatal(err)
	}
	valid := regexp.MustCompile("^[a-z][a-z0-9]*(_[a-z0-9]+)*$")
	for code, message := range errorMessages {
		if !valid.MatchString(code) || message == "" || message == code || documented && !strings.Contains(string(doc), "| `"+code+"` |") {
			t.Errorf("invalid or undocumented code %q", code)
		}
	}
	for status, code := range statusCodes {
		if errorMessages[code] == "" {
			t.Errorf("missing message for HTTP %d", status)
		}
	}
}

func TestMediaRangeErrorEnvelope(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/v1/assistant/avatar/media", nil)
	r.Header.Set("Range", "bytes=25-")
	w := httptest.NewRecorder()
	http.ServeContent(&apiWriter{ResponseWriter: w}, r, "media.mp4", time.Time{}, strings.NewReader("body"))
	var response HTTPError
	if w.Code != 416 || w.Header().Get("Content-Range") != "bytes */4" || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Code != "invalid_range" || response.Error == "" {
		t.Fatal(w.Code, w.Header(), w.Body)
	}
}

func TestUnknownFieldsCannotChangeBrowserLeaseScope(t *testing.T) {
	frame := browserDeviceFrame{payload: []byte(`{"type":"ack","sessionId":"expected","SESSIONID":"other","future":true}`)}
	if err := json.Unmarshal(frame.payload, &frame.fields); err != nil {
		t.Fatal(err)
	}
	var scope struct {
		SessionID string `json:"sessionId"`
	}
	if !frame.decode(&scope, "type", "sessionId") || scope.SessionID != "expected" {
		t.Fatal(scope)
	}
	if frame.decodeLease(&scope, "type", "sessionId") {
		t.Fatal("accepted an unknown lease restriction")
	}
}

func TestRequestFieldPolicy(t *testing.T) {
	for _, tc := range []struct {
		body   string
		strict bool
		want   int
	}{
		{`{"id":"s","extra":{"flag":true}}`, false, 0},
		{`{"id":"s","extra":{"flag":true}}`, true, 400},
		{`{"id":1,"extra":2}`, false, 400},
		{`{"id":"s"}{}`, false, 400},
		{`{"id":"s","extra":"` + strings.Repeat("x", 100) + `"}`, false, 413},
	} {
		var v struct {
			ID string `json:"id"`
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		status, _ := decodeBody(httptest.NewRecorder(), r, &v, 64, tc.strict)
		if status != tc.want || status == 0 && v.ID != "s" {
			t.Fatal(tc, status, v)
		}
	}
}
