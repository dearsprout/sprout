package chat_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestWatcherDirectoryAndEvents(t *testing.T) {
	s, ctx, svc, _, w := scriptFixture(t)
	_, err := svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	handler := server.New(s, server.Config{ExecAvailable: true})
	const path = "/api/v1/watchers"
	detail := path + "/" + w.ID
	var snapshot struct {
		Revision int64
		Watchers []data.Watcher
	}
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, handler, "GET", path, "", 200), &snapshot))
	if len(snapshot.Watchers) != 1 || snapshot.Watchers[0].Script != "" || snapshot.Revision < 1 {
		t.Fatal(snapshot)
	}
	var item struct {
		data.Watcher
		Runs []data.WatcherRun
	}
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, handler, "GET", detail, "", 200), &item))
	if item.Script != w.Script || len(item.Runs) != 1 || item.Runs[0].Trigger != "baseline" {
		t.Fatal(item)
	}
	sqltest.PCRequest(t, handler, "PATCH", detail, `{}`, 400)
	sqltest.PCRequest(t, handler, "PATCH", detail, `{"isEnabled":false,"revision":5}`, 409)
	sqltest.PCRequest(t, handler, "PATCH", detail, `{"isEnabled":false}`, 200)
	sqltest.PCRequest(t, server.New(s, server.Config{}), "PATCH", detail, `{"isEnabled":true}`, 503)
	sqltest.PCRequest(t, handler, "PATCH", detail, `{"isEnabled":true,"revision":2}`, 200)
	for _, url := range []string{path, path + "/events", detail} {
		req := httptest.NewRequest("GET", "http://localhost"+url, nil)
		req.Header.Set("Origin", "https://elsewhere.example")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != 403 {
			t.Fatal("origin", url, response.Code)
		}
	}
	api := httptest.NewServer(handler)
	defer api.Close()
	stream, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(stream, "GET", fmt.Sprintf("%s%s/events?afterSeq=%d", api.URL, path, snapshot.Revision), nil)
	sqltest.Require(t, err)
	res, err := api.Client().Do(req)
	sqltest.Require(t, err)
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	var name string
	var event map[string]any
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(scanner.Text(), "event: "); ok {
			name = value
		}
		if value, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
			sqltest.Require(t, json.Unmarshal([]byte(value), &event))
			break
		}
	}
	if name != "watcher.updated" || event["id"] != w.ID || len(event) != 2 || event["seq"].(float64) <= float64(snapshot.Revision) {
		t.Fatal(name, event, scanner.Err())
	}
	cancel()
	sqltest.PCRequest(t, handler, "DELETE", detail+"?revision=1", "", 409)
	sqltest.PCRequest(t, handler, "DELETE", detail, "", 204)
	sqltest.PCRequest(t, handler, "GET", detail, "", 404)
}
