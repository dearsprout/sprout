package apps_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestDynamicAppPublicationActionsAndSSE(t *testing.T) {
	store, ctx := sqltest.Database(t)
	page, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/index.html")
	sqltest.Require(t, err)
	program, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/server.js")
	sqltest.Require(t, err)
	source := dynamicdata.Source{Title: "进度清单", HTML: string(page), Program: string(program)}
	room, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: source.Title})
	sqltest.Require(t, err)
	another, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "独立的进度清单"})
	sqltest.Require(t, err)
	app := httptest.NewServer(server.New(store, server.Config{}))
	defer app.Close()
	route := "/api/v1/apps/" + room.ID + "/dynamic"
	otherRoute := "/api/v1/apps/" + another.ID + "/dynamic"
	request := func(method, endpoint string, body any, want int, result any) []byte {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			sqltest.Require(t, err)
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, app.URL+endpoint, reader)
		sqltest.Require(t, err)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		sqltest.Require(t, err)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d, %s", method, endpoint, resp.StatusCode, want, raw)
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(raw, result))
		}
		return raw
	}
	request("GET", route, nil, 404, nil)
	bad := source
	bad.HTML += `<img src="sprout-icon:unknown_purse">`
	if _, err := sqltest.SeedDynamicPage(ctx, store, room.ID, bad); err == nil || !strings.Contains(err.Error(), "unknown_purse") {
		t.Fatal(err)
	}
	bad.HTML = source.HTML + strings.Repeat(`<img src="sprout-icon:purse">`, 50)
	if _, err := sqltest.SeedDynamicPage(ctx, store, room.ID, bad); err == nil {
		t.Fatal("oversized illustrations accepted")
	}
	request("GET", route, nil, 404, nil)
	_, err = sqltest.SeedDynamicPage(ctx, store, room.ID, source)
	sqltest.Require(t, err)
	_, err = sqltest.SeedDynamicPage(ctx, store, another.ID, source)
	sqltest.Require(t, err)
	var publication dynamicdata.Publication
	request("GET", route, nil, 200, &publication)
	if !dynamicdata.ValidVersion(publication.Version) || publication.Kind != dynamicdata.Kind ||
		publication.Revision != 1 || publication.AppID != room.ID || len(publication.Resources) != 1 {
		t.Fatalf("publication: %+v", publication)
	}
	versioned := route + "/" + publication.Version
	resource := request("GET", versioned+"/resources/index.html", nil, 200, nil)
	hash := sha256.Sum256(resource)
	expanded, err := icons.ExpandIllustrations(string(page), dynamicdata.MaxPage)
	sqltest.Require(t, err)
	if string(resource) != expanded || publication.Resources[0].SHA256 != hex.EncodeToString(hash[:]) {
		t.Fatal("published resource differs from its descriptor")
	}

	streamCtx, cancelStream := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStream()
	streamRequest, err := http.NewRequestWithContext(streamCtx, "GET", app.URL+"/api/v1/sessions/"+room.ID+"/events", nil)
	sqltest.Require(t, err)
	stream, err := app.Client().Do(streamRequest)
	sqltest.Require(t, err)
	defer stream.Body.Close()
	if stream.StatusCode != 200 || !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE response was %d, %s", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
	readUpdate := func(scanner *bufio.Scanner, revision int64) {
		t.Helper()
		for scanner.Scan() {
			line, data := scanner.Text(), strings.TrimPrefix(scanner.Text(), "data: ")
			if data == line {
				continue
			}
			var event chatdata.Event
			sqltest.Require(t, json.Unmarshal([]byte(data), &event))
			if event.Type != "app.updated" {
				continue
			}
			var update dynamicdata.Update
			sqltest.Require(t, json.Unmarshal(event.Data, &update))
			if update.AppID != room.ID || update.Version != publication.Version ||
				update.Revision != revision || len(update.InvalidatedQueries) != 1 ||
				update.InvalidatedQueries[0] != "list_items" {
				t.Fatalf("update: %+v", update)
			}
			return
		}
		t.Fatalf("revision %d not streamed: %v", revision, scanner.Err())
	}
	scanner := bufio.NewScanner(stream.Body)
	readUpdate(scanner, 1)
	query := map[string]any{"query": "list_items", "args": map[string]any{}}
	action := map[string]any{
		"action": "add_item", "actionCallId": "add-reading-once", "args": map[string]any{"title": "阅读第一章"},
	}
	var written, replay dynamicdata.Reply
	request("POST", versioned+"/actions", action, 201, &written)
	readUpdate(scanner, 2)
	request("POST", versioned+"/actions", action, 200, &replay)
	var writtenData, replayData any
	sqltest.Require(t, json.Unmarshal(written.Data, &writtenData))
	sqltest.Require(t, json.Unmarshal(replay.Data, &replayData))
	if written.Revision != 2 || replay.Revision != written.Revision || !reflect.DeepEqual(writtenData, replayData) {
		t.Fatalf("receipt: %+v, replay: %+v", written, replay)
	}
	action["args"] = map[string]any{"title": "重复编号但不同参数"}
	request("POST", versioned+"/actions", action, 409, nil)
	var reply dynamicdata.Reply
	request("POST", otherRoute+"/"+publication.Version+"/queries", query, 200, &reply)
	if reply.Revision != 1 || strings.Contains(string(reply.Data), "阅读第一章") {
		t.Fatalf("cross-app state: %+v", reply)
	}
	source.HTML = strings.Replace(source.HTML, "<title>进度清单</title>", "<title>新版清单</title>", 1)
	var newVersion dynamicdata.Publication
	_, err = sqltest.SeedDynamicPage(ctx, store, room.ID, source)
	sqltest.Require(t, err)
	request("GET", route, nil, 200, &newVersion)
	if newVersion.Version == publication.Version || newVersion.Revision != 3 {
		t.Fatalf("new version: %+v", newVersion)
	}
	request("POST", versioned+"/queries", query, 409, nil)
	request("GET", versioned+"/resources/index.html", nil, 200, nil)
	request("POST", route+"/"+newVersion.Version+"/queries", query, 200, &reply)
	if reply.Revision != 3 || !strings.Contains(string(reply.Data), "阅读第一章") {
		t.Fatalf("persisted state after publication change: %+v", reply)
	}
	events, err := store.Events(ctx, room.ID, 0, 100)
	sqltest.Require(t, err)
	updates := 0
	for _, event := range events {
		if event.Type == "app.updated" {
			updates++
		}
		if event.Type == "message.created" {
			t.Fatal("ordinary app action wrote a chat message")
		}
	}
	if updates != 3 {
		t.Fatalf("got %d app update events, want 3", updates)
	}
}
