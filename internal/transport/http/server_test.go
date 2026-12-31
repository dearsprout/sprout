package http

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"bufio"
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/job"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type stubStore struct {
	Store
	submissions        []workdata.Submission
	artifactModifiedAt string
}

func (*stubStore) SessionEventCursor(context.Context, string) (int64, error) { return 0, nil }

func (s *stubStore) Submit(_ context.Context, sub workdata.Submission) (workdata.Work, error) {
	if sub.ModelRequest != nil {
		model, err := sub.ModelRequest.Resolve()
		if err != nil {
			return workdata.Work{}, err
		}
		sub.Model, sub.ModelRequest = model, nil
	}
	s.submissions = append(s.submissions, sub)
	return workdata.Work{Submission: sub, Work: job.Work[workdata.Resume]{State: "queued"}}, nil
}

func (*stubStore) Events(_ context.Context, _ string, after int64, _ int) ([]chatdata.Event, error) {
	if after < 3 {
		return []chatdata.Event{{Seq: 3, WorkID: "work-1", Type: "message.created", Data: json.RawMessage(`{"role":"assistant","text":"好"}`)}}, nil
	}
	return nil, nil
}

func (s *stubStore) Resources(_ context.Context, session, kind string) ([]workdata.Resource, error) {
	if session != "session-1" || kind != "file" {
		return nil, nil
	}
	const path = "notes/摘要.txt"
	data, err := json.Marshal(struct {
		Path       string `json:"path"`
		Body       string `json:"body"`
		ModifiedAt string `json:"modified_at,omitempty"`
	}{path, "plain <script>text</script>", s.artifactModifiedAt})
	return []workdata.Resource{{Kind: "file", ID: path, Data: data}}, err
}

func TestArtifactListIsSessionScoped(t *testing.T) {
	const modifiedAt = "2026-11-30T14:33:12.345678Z"
	for _, item := range []struct {
		session    string
		count      int
		storedTime string
		wantTime   string
	}{
		{"session-1", 1, modifiedAt, modifiedAt},
		{"session-1", 1, "2026-11-30T22:33:12.345678+08:00", modifiedAt},
		{"session-1", 1, "", ""},
		{"session-1", 1, "unavailable", ""},
		{"session-1", 1, "9999-12-31T20:00:00-08:00", ""},
		{"session-2", 0, modifiedAt, ""},
	} {
		api := newTestServer(&stubStore{artifactModifiedAt: item.storedTime}, Config{})
		request := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/sessions/"+item.session+"/files", nil)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, request)
		var files []artifactMetadata
		if err := json.Unmarshal(response.Body.Bytes(), &files); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || len(files) != item.count || strings.Contains(response.Body.String(), "script") {
			t.Fatalf("%s: status %d, response %s", item.session, response.Code, response.Body)
		}
		if len(files) == 1 && (files[0].Path != "notes/摘要.txt" || files[0].Size != 27) {
			t.Fatalf("file metadata: %+v", files[0])
		}
		if item.wantTime != "" && files[0].ModifiedAt.Format(time.RFC3339Nano) != item.wantTime {
			t.Fatalf("file modification time: %s, want %s", files[0].ModifiedAt, item.wantTime)
		}
		if strings.Contains(response.Body.String(), `"modifiedAt"`) != (item.wantTime != "") {
			t.Fatalf("unexpected modification time field for %s: %s", item.session, response.Body)
		}
	}
}

func TestSubmitValidation(t *testing.T) {
	store := &stubStore{}
	api := newTestServer(store, Config{Models: []string{"one", "two"}})
	for _, tc := range []struct {
		name, host, origin, contentType, body string
		status                                int
	}{
		{"valid", "localhost:8780", "http://localhost:8780", "application/json", `{"id":"call-1","text":"你好","model":"two"}`, http.StatusAccepted},
		{"rebindingHost", "external.example:8780", "", "application/json", `{"text":"hello"}`, http.StatusForbidden},
		{"otherOrigin", "localhost:8780", "http://localhost:4444", "application/json", `{"text":"hello"}`, http.StatusForbidden},
		{"wrongMediaType", "localhost:8780", "", "text/plain", `{"text":"hello"}`, http.StatusUnsupportedMediaType},
		{"unknownModel", "localhost:8780", "", "application/json", `{"text":"hello","model":"unknown"}`, http.StatusBadRequest},
		{"unknownField", "localhost:8780", "", "application/json", `{"text":"hello","kind":"unknown"}`, http.StatusAccepted},
		{"secondObject", "localhost:8780", "", "application/json", `{"text":"hello"}{}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/v1/sessions/s1/messages", strings.NewReader(tc.body))
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			r.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
	if len(store.submissions) != 2 {
		t.Fatalf("accepted %d submissions, want 2", len(store.submissions))
	}
	got := store.submissions[0]
	if got.Kind != "chat" || got.Model != "two" || got.SessionID != "s1" || got.ID != "call-1" {
		t.Fatalf("unexpected submission: %+v", got)
	}
}

func TestLANRequestValidation(t *testing.T) {
	for _, tc := range []struct {
		name, listen, host, origin string
		status                     int
	}{
		{"same origin", "192.168.1.6:8780", "192.168.1.6:8780", "http://192.168.1.6:8780", http.StatusOK},
		{"default port", "192.168.1.6:80", "192.168.1.6", "http://192.168.1.6", http.StatusOK},
		{"wrong host", "192.168.1.6:8780", "external.example:8780", "", http.StatusForbidden},
		{"wrong port", "192.168.1.6:8780", "192.168.1.6:80", "", http.StatusForbidden},
		{"cross origin", "192.168.1.6:8780", "192.168.1.6:8780", "http://external.example", http.StatusForbidden},
		{"corporate 30.x exact", "30.12.34.56:8780", "30.12.34.56:8780", "http://30.12.34.56:8780", http.StatusOK},
		{"corporate 30.x wrong host", "30.12.34.56:8780", "30.12.34.57:8780", "", http.StatusForbidden},
		{"wildcard loopback ip", "0.0.0.0:8780", "127.0.0.1:8780", "http://127.0.0.1:8780", http.StatusOK},
		{"wildcard localhost", "0.0.0.0:8780", "localhost:8780", "http://localhost:8780", http.StatusOK},
		{"wildcard wrong port", "0.0.0.0:8780", "127.0.0.1:9999", "", http.StatusForbidden},
		{"wildcard external domain", "0.0.0.0:8780", "external.example:8780", "", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := newTestServer(&stubStore{}, Config{ListenAddress: tc.listen})
			r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/v1/models", nil)
			r.Header.Set("Origin", tc.origin)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}

func TestResumeEventStream(t *testing.T) {
	api := httptest.NewServer(newTestServer(&stubStore{}, Config{}))
	defer api.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api.URL+"/api/v1/sessions/session-1/events?afterSeq=9", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Last-Event-ID", "2")
	res, err := api.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if value := res.Header.Get("Content-Type"); !strings.HasPrefix(value, "text/event-stream") {
		t.Fatalf("content type: %s", value)
	}
	reader := bufio.NewReader(res.Body)
	for _, want := range []string{": connected\n", "\n", "id: 3\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || line != want {
			t.Fatalf("read %q (%v), want %q", line, err, want)
		}
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var result chatdata.Event
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &result); err != nil {
		t.Fatal(err)
	}
	if result.Seq != 3 || result.WorkID != "work-1" || result.Type != "message.created" || string(result.Data) != `{"role":"assistant","text":"好"}` {
		t.Fatalf("event = %+v", result)
	}
}

func TestWebUIAndArtifact(t *testing.T) {
	assets := fstest.MapFS{"index.html": {Data: []byte("<html>Sprout</html>")}}
	api := newTestServer(&stubStore{}, Config{Assets: assets})
	for _, tc := range []struct {
		path       string
		code       int
		content    string
		attachment bool
	}{
		{"/", 200, "<html>Sprout</html>", false},
		{"/api/v1/missing", 404, `"code":"not_found"`, false},
		{"/api/v1/sessions/session-1/files?path=notes%2F%E6%91%98%E8%A6%81.txt", 200, "plain <script>text</script>", true},
		{"/api/v1/sessions/session-2/files?path=notes%2F%E6%91%98%E8%A6%81.txt", 404, "artifact not found", false},
		{"/api/v1/sessions/session-1/files?path=..%2FREADME.md", 400, "invalid artifact path", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost:8780"+tc.path, nil)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		res := w.Result()
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.code || !strings.Contains(string(body), tc.content) {
			t.Fatalf("%s: status %d: %q (%v)", tc.path, res.StatusCode, body, err)
		}
		if tc.attachment && (!strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") ||
			!strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment;")) {
			t.Fatalf("unsafe artifact response headers: %v", res.Header)
		}
	}
}

func TestImportedSessionID(t *testing.T) {
	store := &stubStore{}
	api := newTestServer(store, Config{Models: []string{"one"}})
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8780/api/v1/sessions/%E6%97%A7%20%E4%BC%9A%E8%AF%9D%2F1/messages", strings.NewReader(`{"text":"继续"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != http.StatusAccepted || len(store.submissions) != 1 || store.submissions[0].SessionID != "旧 会话/1" {
		t.Fatalf("could not reach imported session: %d, %+v", w.Code, store.submissions)
	}
}
