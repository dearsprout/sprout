package http

import (
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"bufio"
	"context"
	"encoding/json"

	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type assistantStatusStub struct {
	Store
	status atomic.Pointer[activitydata.AssistantStatus]
}

func (s *assistantStatusStub) AssistantStatus(_ context.Context, sessionID string) (activitydata.AssistantStatus, error) {
	now := time.Now().UTC()
	if sessionID == "session-2" {
		return activitydata.AssistantStatus{
			SessionID: sessionID, Status: activitydata.AssistantOnline, Label: "空闲", Revision: "separate",
			ObservedAt: now, ValidUntil: now.Add(30 * time.Second),
		}, nil
	}
	if sessionID != "session-1" {
		return activitydata.AssistantStatus{}, recorderr.ErrNotFound
	}
	status := *s.status.Load()
	if status.ObservedAt.IsZero() {
		status.ObservedAt = now
	}
	return status, nil
}

func TestAssistantStatusSnapshot(t *testing.T) {
	handler := newTestServer(&assistantStatusStub{}, Config{})
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/v1/sessions/session-2/assistant-status", http.StatusOK},
		{"/api/v1/sessions/missing/assistant-status", http.StatusNotFound},
		{"/api/v1/sessions/missing/assistant-status/events", http.StatusNotFound},
		{"/api/v1/sessions/%20/assistant-status", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+tc.path, nil))
		if w.Code != tc.code {
			t.Fatalf("%s status %d: %s", tc.path, w.Code, w.Body)
		}
		if tc.code == http.StatusOK {
			var snapshot activitydata.AssistantStatus
			if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.SessionID != "session-2" || snapshot.Status != activitydata.AssistantOnline || snapshot.Revision != "separate" ||
				strings.Contains(w.Body.String(), `"workId"`) || strings.Contains(w.Body.String(), `"updatedAt"`) {
				t.Fatalf("unexpected idle snapshot: %s", w.Body)
			}
		}
	}
}

func TestAssistantStatusStreamRefreshesAndReconnects(t *testing.T) {
	store := &assistantStatusStub{}
	api := httptest.NewServer(newTestServer(store, Config{}))
	defer api.Close()
	open := func(sessionID, after string) (*bufio.Reader, func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		t.Cleanup(cancel)
		path := api.URL + "/api/v1/sessions/" + sessionID + "/assistant-status/events"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Last-Event-ID", after)
		res, err := api.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			res.Body.Close()
			t.Fatalf("unexpected status stream response: %d %v", res.StatusCode, res.Header)
		}
		return bufio.NewReader(res.Body), func() {
			cancel()
			res.Body.Close()
		}
	}
	read := func(reader *bufio.Reader, revision string) activitydata.AssistantStatus {
		t.Helper()
		for _, want := range []string{"event: assistant.status\n", "id: " + revision + "\n"} {
			line, err := reader.ReadString('\n')
			if err != nil || line != want {
				t.Fatalf("frame header = %q (%v), want %q", line, err, want)
			}
		}
		line, err := reader.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, "data: ") {
			t.Fatalf("frame data = %q (%v)", line, err)
		}
		var snapshot activitydata.AssistantStatus
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snapshot); err != nil {
			t.Fatal(err)
		}
		if end, err := reader.ReadString('\n'); end != "\n" || err != nil {
			t.Fatalf("frame terminator = %q (%v)", end, err)
		}
		if snapshot.Revision != revision {
			t.Fatalf("revision = %q, want %q", snapshot.Revision, revision)
		}
		return snapshot
	}

	responding := activitydata.AssistantStatus{
		SessionID: "session-1", Status: activitydata.AssistantResponding, Label: "正在回复", Revision: "responding",
		ActivityDescription: "设置目标", MessageID: "message-1",
		WorkID: "work-1", WorkKind: "chat", RunningCount: 1, ValidUntil: time.Now().UTC().Add(2 * time.Second),
	}
	store.status.Store(&responding)
	reader, closeFirst := open("session-1", "expired-opaque-revision")
	defer closeFirst()
	first := read(reader, "responding")
	if first.SessionID != "session-1" || first.Status != activitydata.AssistantResponding || first.WorkID != "work-1" ||
		first.ActivityDescription != "设置目标" || first.MessageID != "message-1" {
		t.Fatalf("first snapshot = %+v", first)
	}
	renewed := responding
	renewed.ValidUntil = time.Now().UTC().Add(20 * time.Second)
	store.status.Store(&renewed)
	refresh := read(reader, "responding")
	if !refresh.ObservedAt.After(first.ObservedAt) || !refresh.ValidUntil.After(first.ValidUntil) {
		t.Fatalf("snapshot did not refresh after renewal: first=%+v refresh=%+v", first, refresh)
	}

	idle := activitydata.AssistantStatus{
		SessionID: "session-1", Status: activitydata.AssistantOnline, Label: "空闲", Revision: "online",
		ValidUntil: time.Now().UTC().Add(30 * time.Second),
	}
	store.status.Store(&idle)
	end := read(reader, "online")
	if end.Status != activitydata.AssistantOnline || end.WorkID != "" || end.ActivityDescription != "" || end.MessageID != "" {
		t.Fatalf("idle update = %+v", end)
	}
	heartbeat := idle
	heartbeat.ObservedAt = end.ObservedAt.Add(11 * time.Second)
	heartbeat.ValidUntil = heartbeat.ObservedAt.Add(30 * time.Second)
	store.status.Store(&heartbeat)
	if latest := read(reader, "online"); !latest.ValidUntil.Equal(heartbeat.ValidUntil) {
		t.Fatalf("idle heartbeat = %+v", latest)
	}
	closeFirst()
	reconnected, closeReconnect := open("session-1", "responding")
	defer closeReconnect()
	if latest := read(reconnected, "online"); latest.SessionID != "session-1" || latest.Status != activitydata.AssistantOnline {
		t.Fatalf("reconnected snapshot = %+v", latest)
	}
	other, closeOther := open("session-2", "online")
	defer closeOther()
	if switched := read(other, "separate"); switched.SessionID != "session-2" || switched.WorkID != "" {
		t.Fatalf("switched snapshot = %+v", switched)
	}
}

type assistantStatusReadAttempt struct {
	ctx      context.Context
	snapshot chan activitydata.AssistantStatus
}

type assistantStatusReadGate struct {
	Store
	reads chan assistantStatusReadAttempt
}

func (s *assistantStatusReadGate) AssistantStatus(ctx context.Context, _ string) (activitydata.AssistantStatus, error) {
	read := assistantStatusReadAttempt{ctx: ctx, snapshot: make(chan activitydata.AssistantStatus, 1)}
	select {
	case s.reads <- read:
	case <-ctx.Done():
		return activitydata.AssistantStatus{}, ctx.Err()
	}
	select {
	case snapshot := <-read.snapshot:
		return snapshot, nil
	case <-ctx.Done():
		return activitydata.AssistantStatus{}, ctx.Err()
	}
}

func TestAssistantStatusPollsOncePerSessionAndCancelsLastRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	store := &assistantStatusReadGate{reads: make(chan assistantStatusReadAttempt)}
	a := &activityRoutes{store: store}
	read := func() assistantStatusReadAttempt {
		t.Helper()
		select {
		case result := <-store.reads:
			return result
		case <-ctx.Done():
			t.Fatal("status read did not start")
			return assistantStatusReadAttempt{}
		}
	}
	observe := func(read assistantStatusReadAttempt, revision string) {
		now := time.Now().UTC()
		read.snapshot <- activitydata.AssistantStatus{
			SessionID: "session-1", Revision: revision, ObservedAt: now, ValidUntil: now.Add(time.Minute),
		}
	}
	assertSnapshot := func(updates <-chan assistantStatusUpdate, revision string) activitydata.AssistantStatus {
		t.Helper()
		result, err := receiveAssistantStatus(ctx, updates)
		if err != nil || result.Revision != revision {
			t.Fatalf("received %+v (%v), want %s", result, err, revision)
		}
		return result
	}

	first, releaseFirst := a.subscribeAssistantStatus("session-1")
	defer releaseFirst()
	initial := read()
	second, releaseSecond := a.subscribeAssistantStatus("session-1")
	defer releaseSecond()
	observe(initial, "before-second-subscriber")
	assertSnapshot(first, "before-second-subscriber")
	observe(read(), "fresh-for-both")
	left := assertSnapshot(first, "fresh-for-both")
	right := assertSnapshot(second, "fresh-for-both")
	if !left.ObservedAt.Equal(right.ObservedAt) {
		t.Fatalf("subscribers got different observations: %+v %+v", left, right)
	}
	observe(read(), "shared-poll")
	assertSnapshot(first, "shared-poll")
	assertSnapshot(second, "shared-poll")
	releaseFirst()
	inFlight := read()
	releaseSecond()
	select {
	case <-inFlight.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("last subscriber leaving did not cancel its active read")
	}
	a.statusFeeds.mu.Lock()
	defer a.statusFeeds.mu.Unlock()
	if len(a.statusFeeds.sessions) != 0 {
		t.Fatal("a feed stayed registered after both subscribers left")
	}
}

func TestAssistantStatusDropsExpiredSnapshots(t *testing.T) {
	updates := make(chan assistantStatusUpdate, 2)
	updates <- assistantStatusUpdate{snapshot: activitydata.AssistantStatus{Revision: "expired"}, expires: time.Now().Add(-time.Second)}
	updates <- assistantStatusUpdate{snapshot: activitydata.AssistantStatus{Revision: "current"}, expires: time.Now().Add(time.Minute)}
	status, err := receiveAssistantStatus(t.Context(), updates)
	if err != nil || status.Revision != "current" {
		t.Fatalf("received %+v (%v), want current", status, err)
	}
}
