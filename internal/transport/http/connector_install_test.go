package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type installingCatalog struct {
	*connector.Catalog
	notify func()
}

func (c *installingCatalog) HasLiveGateway() bool { return true }
func (c *installingCatalog) Install(_ context.Context, id string, notify func()) (cc.Entry, bool, error) {
	switch id {
	case "github":
		c.notify = notify
		return cc.Entry{Definition: cc.Definition{ID: id}, Installation: &cc.Installation{Name: "GitHub CLI", State: "installing"}, UnavailableReason: "需要先安装 GitHub CLI", AllowedActions: []string{}}, true, nil
	case "present":
		return cc.Entry{Definition: cc.Definition{ID: id}, Available: true}, false, nil
	default:
		return cc.Entry{}, false, cc.ErrNotFound
	}
}

func TestConnectorInstallHTTP(t *testing.T) {
	base, _ := connector.New()
	c := &installingCatalog{Catalog: base}
	routes := connectorRoutes{connectors: c}
	mux := http.NewServeMux()
	routes.register(mux)
	post := func(id, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "http://localhost/api/v1/connectors/"+id+"/install", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	post("unknown", "{}", 404)
	post("github", `{"url":"https://example.org"}`, 400)
	var entry cc.Entry
	raw := post("github", "{}", 202)
	if err := json.Unmarshal([]byte(raw), &entry); err != nil || entry.Installation == nil || entry.Installation.State != "installing" || entry.Available {
		t.Fatal(raw)
	}
	rev := routes.connectorUpdates.current()
	c.notify()
	if routes.connectorUpdates.current() != rev+1 {
		t.Fatal("missing completion signal")
	}
	if raw = post("present", "", 200); strings.Contains(raw, "installation") || !strings.Contains(raw, `"available":true`) {
		t.Fatal(raw)
	}
}
