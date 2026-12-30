package integration_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	channel "github.com/dearsprout/sprout/internal/transport/channels"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestChannelDirectoryShowsRecoveryWithoutChangingLink(t *testing.T) {
	store, ctx := sqltest.Database(t)
	counts := func() [3]int {
		t.Helper()
		var result [3]int
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM sessions),
			(SELECT count(*) FROM messages), (SELECT count(*) FROM work_items)`).Scan(&result[0], &result[1], &result[2]))
		return result
	}
	before := counts()
	read := func(app *httptest.Server, path string, want int) []byte {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, app.URL+"/api/v1/channels"+path, nil)
		sqltest.Require(t, err)
		response, err := app.Client().Do(request)
		sqltest.Require(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		sqltest.Require(t, err)
		if response.StatusCode != want {
			t.Fatalf("GET %s = %d: %s", path, response.StatusCode, body)
		}
		return body
	}
	baseline := httptest.NewServer(server.New(store, server.Config{}))
	t.Cleanup(baseline.Close)
	if body := read(baseline, "", http.StatusOK); strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("empty directory = %s", body)
	}
	read(baseline, "/network-fixture", http.StatusNotFound)

	var current atomic.Value
	current.Store(channel.Snapshot{Status: channel.Linked})
	legacy := channel.Registration{ID: "legacy-fixture", Name: "Legacy channel",
		ReadStatus: func(context.Context) (channel.Status, error) { return channel.Linked, nil }}
	network := channel.Registration{ID: "network-fixture", Name: "Network channel", Description: "Controlled state",
		ReadSnapshot: func(context.Context) (channel.Snapshot, error) { return current.Load().(channel.Snapshot), nil }}
	ambiguous := network
	ambiguous.ReadStatus = legacy.ReadStatus
	if _, err := channel.New(ambiguous); err == nil {
		t.Fatal("registration accepted both status readers")
	}
	catalog, err := channel.New(network, legacy)
	sqltest.Require(t, err)
	app := httptest.NewServer(server.New(store, server.Config{Channels: catalog}))
	t.Cleanup(app.Close)
	for _, path := range []string{"", "/network-fixture", "/legacy-fixture"} {
		if body := read(app, path, http.StatusOK); strings.Contains(string(body), "connectionState") {
			t.Fatalf("GET %s inferred transport evidence: %s", path, body)
		}
	}

	current.Store(channel.Snapshot{Status: channel.Linked, ConnectionState: channel.Reconnecting})
	var directory []channel.Entry
	sqltest.Require(t, json.Unmarshal(read(app, "", http.StatusOK), &directory))
	if len(directory) != 2 || directory[0].ID != legacy.ID || directory[0].ConnectionState != "" ||
		directory[1].ID != network.ID || directory[1].Status != channel.Linked || !directory[1].Available ||
		directory[1].ConnectionState != channel.Reconnecting {
		t.Fatalf("unexpected directory during recovery: %+v", directory)
	}
	body := read(app, "/network-fixture", http.StatusOK)
	var detail channel.Entry
	sqltest.Require(t, json.Unmarshal(body, &detail))
	if detail != directory[1] {
		t.Fatalf("directory and detail diverged: %+v / %+v", directory[1], detail)
	}
	var oldClient struct {
		ID, Name, Description string
		Status                channel.Status
		Available             bool
	}
	sqltest.Require(t, json.Unmarshal(body, &oldClient))
	if oldClient.ID != network.ID || oldClient.Name != network.Name || oldClient.Description != network.Description ||
		oldClient.Status != channel.Linked || !oldClient.Available {
		t.Fatalf("legacy payload changed: %+v", oldClient)
	}
	for _, invalid := range []channel.Snapshot{
		{Status: channel.LinkPending, ConnectionState: channel.Reconnecting},
		{Status: channel.Unavailable, ConnectionState: channel.Connected},
		{Status: channel.Linked, ConnectionState: "fixture-private-invalid-state"},
	} {
		current.Store(invalid)
		for _, path := range []string{"", "/network-fixture"} {
			body := read(app, path, http.StatusServiceUnavailable)
			if strings.TrimSpace(string(body)) != `{"error":"channel status unavailable","code":"unavailable"}` {
				t.Fatalf("GET %s disclosed invalid adapter state: %s", path, body)
			}
		}
	}
	current.Store(channel.Snapshot{Status: channel.Unavailable})
	detail = channel.Entry{}
	sqltest.Require(t, json.Unmarshal(read(app, "/network-fixture", http.StatusOK), &detail))
	if detail.Available || detail.Status != channel.Unavailable || detail.ConnectionState != "" {
		t.Fatalf("known unavailable transport was not a successful status read: %+v", detail)
	}
	current.Store(channel.Snapshot{Status: channel.Linked, ConnectionState: channel.Connected})
	sqltest.Require(t, json.Unmarshal(read(app, "", http.StatusOK), &directory))
	sqltest.Require(t, json.Unmarshal(read(app, "/network-fixture", http.StatusOK), &detail))
	if len(directory) != 2 || detail != directory[1] || detail.ConnectionState != channel.Connected ||
		!detail.Available || detail.Status != channel.Linked {
		t.Fatalf("recovered link was not reported: %+v / %+v", directory, detail)
	}
	if after := counts(); after != before {
		t.Fatalf("channel reads mutated sessions, messages or work: %v -> %v", before, after)
	}
}
