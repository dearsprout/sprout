package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestBrowserRunControlAndSessionIsolation(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	engine := &sqltest.BrowserFixture{}
	snapshotFiles, _ := browserSnapshotFiles(t, store)
	manager := browser.New(lifetime, store, engine, browser.WithSnapshots(snapshotFiles))
	defer func() { cancel(); manager.Wait() }()
	sqltest.Require(t, manager.Recover(ctx))

	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	work, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "browse"})
	sqltest.Require(t, err)
	t.Cleanup(func() { _ = store.CancelWork(context.Background(), work.ID) })
	const address = "https://example.com/fixture?secret=only-in-page"
	if _, err := manager.OpenApproved(ctx, other.ID, work.ID, recorderr.NewID(), "", address, "https://example.com"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("associated a cross-session work: %v", err)
	}
	runID := recorderr.NewID()
	start, err := manager.OpenApproved(ctx, session.ID, work.ID, runID, "", address, "https://example.com")
	sqltest.Require(t, err)
	if start.Run.Status != browsercontract.Ready || start.Run.Revision < 2 || start.Run.WorkID != work.ID ||
		start.Run.URL != "https://example.com/fixture" || start.Run.Title != "Fixture" {
		t.Fatalf("open = %+v", start.Run)
	}
	repeated, err := manager.OpenApproved(ctx, session.ID, work.ID, runID, "", address, "https://example.com")
	sqltest.Require(t, err)
	if repeated.Page != nil || repeated.Run.Revision != start.Run.Revision || engine.Refs != 1 {
		t.Fatalf("repeated open = %+v, refs = %d", repeated, engine.Refs)
	}

	api := server.New(store, server.Config{Browser: manager})
	request := func(method, path string, action *browsercontract.Action, want int, result any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(action)
		sqltest.Require(t, err)
		req := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(payload)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		api.ServeHTTP(resp, req)
		if resp.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, resp.Code, want, resp.Body.String())
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(resp.Body.Bytes(), result))
		}
		return resp
	}

	base := "/api/v1/sessions/" + session.ID + "/browser-runs"
	path := base + "/" + runID
	otherBase := "/api/v1/sessions/" + other.ID + "/browser-runs"
	var list browsercontract.List
	request(http.MethodGet, otherBase, nil, http.StatusOK, &list)
	if !list.Available || len(list.Runs) != 0 {
		t.Fatalf("other session browser list = %+v", list)
	}
	var directory browserdata.BrowserHistory
	raw := request(http.MethodGet, "/api/v1/browser/runs", nil, http.StatusOK, &directory).Body.Bytes()
	if !directory.Available || len(directory.Runs) != 1 || directory.Runs[0].SessionID != session.ID || directory.Runs[0].ID != runID || directory.Runs[0].Status != "ready" {
		t.Fatalf("directory = %s", raw)
	}
	for _, private := range []string{"example.com", "secret", "allowedActions", "deviceId", "deviceLease", "tabs", "streamModes", "url", "reason"} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatalf("directory exposed %s: %s", private, raw)
		}
	}
	request(http.MethodGet, "/api/v1/browser/runs/"+runID+"/preview", nil, http.StatusNotFound, nil)
	request(http.MethodGet, otherBase+"/"+runID, nil, http.StatusNotFound, nil)
	request(http.MethodPost, otherBase+"/"+runID+"/actions", &browsercontract.Action{Kind: "takeover", Revision: start.Run.Revision}, http.StatusNotFound, nil)
	request(http.MethodGet, otherBase+"/"+runID+"/stream", nil, http.StatusNotFound, nil)
	request(http.MethodGet, otherBase+"/"+runID+"/preview", nil, http.StatusNotFound, nil)

	preview := request(http.MethodGet, path+"/preview", nil, http.StatusOK, nil)
	if preview.Header().Get("Content-Type") != "image/png" || preview.Header().Get("Cache-Control") != "private, no-store" ||
		preview.Header().Get("X-Sprout-Frame-Id") != "" {
		t.Fatalf("preview headers = %v", preview.Header())
	}
	_, err = png.Decode(preview.Body)
	sqltest.Require(t, err)

	waiting, err := store.BrowserRun(ctx, session.ID, runID)
	sqltest.Require(t, err)
	waiting.Status, waiting.Reason = browsercontract.WaitingForUser, "please confirm"
	_, err = store.UpdateBrowserRun(ctx, waiting)
	sqltest.Require(t, err)
	snapshot, err := manager.Get(ctx, session.ID, runID)
	sqltest.Require(t, err)
	paused := browsercontract.Result{Run: snapshot}
	if paused.Run.Status != browsercontract.WaitingForUser || paused.Run.Reason != "please confirm" || !slices.Contains(paused.Run.AllowedActions, "takeover") {
		t.Fatalf("paused = %+v", paused)
	}
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "takeover", Revision: start.Run.Revision}, http.StatusConflict, nil)
	var manual browsercontract.Result
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "takeover", Revision: paused.Run.Revision}, http.StatusOK, &manual)
	if manual.Run.Controller != browsercontract.User || slices.Contains(manual.Run.AllowedActions, "takeover") {
		t.Fatalf("manual = %+v", manual)
	}
	if _, err := manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: "observe"}); !errors.Is(err, browsercontract.ErrControl) {
		t.Fatalf("assistant retained control: %v", err)
	}

	stale := start.Page.Elements[0].Ref
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "click", Ref: stale, Revision: manual.Run.Revision}, http.StatusConflict, nil)
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "observe", Revision: manual.Run.Revision}, http.StatusOK, &manual)
	manualRef := manual.Page.Elements[0].Ref
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "click", Ref: manualRef, Revision: manual.Run.Revision}, http.StatusOK, &manual)
	manualRef = manual.Page.Elements[0].Ref
	request(http.MethodPost, path+"/actions", &browsercontract.Action{Kind: "return", Revision: manual.Run.Revision}, http.StatusOK, &manual)
	if manual.Run.Controller != browsercontract.Assistant || manual.Run.Status != browsercontract.Ready {
		t.Fatalf("returned = %+v", manual.Run)
	}
	for _, ref := range []string{stale, manualRef} {
		// Returning control does not grant website access. This fixture has no
		// navigation authorizer, so authorization must stop before using a ref.
		var approval *browsercontract.NavigationApproval
		if _, err := manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: "click", Ref: ref}); !errors.As(err, &approval) {
			t.Fatalf("returned window bypassed authorization with reference %q: %v", ref, err)
		}
	}
	stop := &browsercontract.Action{Kind: "stop_task", Revision: manual.Run.Revision}
	request(http.MethodPost, otherBase+"/"+runID+"/actions", stop, http.StatusNotFound, nil)
	for range 2 {
		var stopped browsercontract.Result
		request(http.MethodPost, path+"/actions", stop, http.StatusOK, &stopped)
		if stopped.Run.WorkStatus != "cancelled" || stopped.Run.Status != browsercontract.Ready ||
			stopped.Run.ID != runID || engine.Closed.Load() || !slices.Contains(stopped.Run.AllowedActions, "takeover") {
			t.Fatalf("stopping linked work changed its browser: %+v", stopped.Run)
		}
	}
	closed, err := manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: "close"})
	sqltest.Require(t, err)
	if closed.Run.Status != browsercontract.Closed || !engine.Closed.Load() || len(closed.Run.AllowedActions) != 1 || closed.Run.AllowedActions[0] != "preview" {
		t.Fatalf("closed = %+v", closed.Run)
	}
	request(http.MethodGet, path+"/preview", nil, http.StatusOK, nil)
	request(http.MethodGet, base, nil, http.StatusOK, &list)
	if len(list.Runs) != 1 || list.Runs[0].Controller != browsercontract.None {
		t.Fatalf("reconnect = %+v", list)
	}
}

type unavailableBrowserWrites struct{ browsercontract.Store }

func (unavailableBrowserWrites) UpdateBrowserRun(context.Context, browsercontract.Run) (browsercontract.Run, error) {
	return browsercontract.Run{}, errors.New("database disconnected")
}

func TestBrowserRunHidesFailedStartupAndRecoversPersistedState(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	engine := &sqltest.BrowserFixture{}
	manager := browser.New(lifetime, unavailableBrowserWrites{store}, engine)
	defer func() { cancel(); manager.Wait() }()
	session, err := store.CreateSession(ctx, chatdata.SessionInput{})
	sqltest.Require(t, err)
	run := recorderr.NewID()
	if _, err := manager.OpenApproved(ctx, session.ID, "", run, "", "https://example.com/", "https://example.com"); err == nil || !engine.Closed.Load() {
		t.Fatalf("startup persistence failure left a live engine: %v", err)
	}
	snapshot, err := manager.Get(ctx, session.ID, run)
	sqltest.Require(t, err)
	if snapshot.Status != browsercontract.Interrupted || len(snapshot.AllowedActions) != 0 {
		t.Fatalf("orphaned window = %+v", snapshot)
	}
	restarted := browser.New(ctx, store, nil)
	sqltest.Require(t, restarted.Recover(ctx))
	snapshot, err = restarted.Get(ctx, session.ID, run)
	sqltest.Require(t, err)
	if snapshot.Status != browsercontract.Interrupted || snapshot.Reason != "daemon_restarted" || snapshot.Revision != 2 {
		t.Fatalf("recovered window = %+v", snapshot)
	}
}
