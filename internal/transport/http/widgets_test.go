package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/widgets"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestWidgetShellAndStateAPI(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "图"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	id := record.NewID()
	const fragment = "<h1>disk usage</h1>"
	sqltest.Require(t, (widgets.Service{Store: s}).Create(ctx, w, id, fragment, "磁盘", "已用 2 GB", false))
	handler := server.New(s, server.Config{})
	do := func(method, path, body, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s got %d expected %d: %.180s", method, path, rec.Code, status, rec.Body.String())
		}
		return rec
	}
	shell := do(http.MethodGet, "/api/v1/widgets/shell", "", "", 200)
	policy := shell.Header().Get("Content-Security-Policy")
	for _, rule := range []string{"sandbox allow-scripts", "frame-ancestors 'self'", "default-src 'none'", "connect-src 'none'", "frame-src 'none'", "form-action 'none'", "img-src data: https:"} {
		if !strings.Contains(policy, rule) {
			t.Fatal(policy)
		}
	}
	if shell.Header().Get("Cache-Control") != "no-store" || shell.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(shell.Header().Get("Permissions-Policy"), "geolocation=()") ||
		strings.Contains(policy, "allow-same-origin") || !strings.HasPrefix(shell.Header().Get("Content-Type"), "text/html") || strings.Contains(shell.Body.String(), fragment) || !strings.Contains(shell.Body.String(), "sproutWidgetHost") {
		t.Fatal("invalid shell")
	}
	base := "/api/v1/sessions/" + sid + "/widgets/" + id
	raw := do("GET", base, "", "", 200)
	var widget data.Widget
	sqltest.Require(t, json.Unmarshal(raw.Body.Bytes(), &widget))
	if raw.Header().Get("Cache-Control") != "no-store" || widget.HTML != fragment || widget.ID != id || widget.SessionID != sid || widget.Version != 0 || string(widget.Value) != "{}" {
		t.Fatal(widget)
	}
	foreign := "/api/v1/sessions/other/widgets/" + id
	do("GET", foreign, "", "", 404)
	do("GET", foreign+"/state", "", "", 404)
	do("GET", base, "", "null", 403)
	do("GET", base, "", "https://foreign.example", 403)
	path := base + "/state"
	const body = `{"state":{"count":2},"stateVersion":0}`
	do("PUT", foreign+"/state", body, "", 404)
	for _, bad := range []string{`{}`, `{"state":{}}`, `{"stateVersion":null,"state":{}}`, `{"stateVersion":-1,"state":{}}`, `{"stateVersion":0,"state":[]}`, `{"stateVersion":0,"state":null}`, `{"state":{"x":"` + strings.Repeat("a", 65536) + `"},"stateVersion":0}`} {
		do("PUT", path, bad, "", 400)
	}
	do("PUT", path, body, "null", 403)
	result := do("PUT", path, body, "http://localhost", 200)
	do("PUT", path, body, "", 409)
	current := do("GET", path, "", "", 200)
	if current.Body.String() != result.Body.String() || !strings.Contains(current.Body.String(), `"stateVersion":1`) || !strings.Contains(current.Body.String(), `"count":2`) {
		t.Fatal(current.Body.String())
	}
	exact := `{"x":"` + strings.Repeat("/", data.MaxState-8) + `"}`
	do("PUT", path, `{"state":`+exact+`,"stateVersion":1}`, "", 200)
	do("PUT", path, `{"state":{"x":"`+strings.Repeat("/", data.MaxState-7)+`"},"stateVersion":2}`, "", 400)
}
