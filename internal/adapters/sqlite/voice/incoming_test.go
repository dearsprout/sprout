package voice_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	product "github.com/dearsprout/sprout/internal/features/voice"
	v "github.com/dearsprout/sprout/internal/features/voice/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	record "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func incomingWork(t *testing.T) (*sqlite.Store, context.Context, work.Work) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	t.Cleanup(cancel)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "打电话告诉我日程"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "caller", time.Minute)
	sqltest.Require(t, err)
	return s, ctx, w
}

func TestIncomingLifecycle(t *testing.T) {
	s, ctx, w := incomingWork(t)
	manager := realtime.NewManager(ctx, &realtime.RealtimeProvider{}, nil, nil)
	calls := &product.IncomingCalls{Store: s, Calls: manager}
	r := tools.New(s, nil, nil, nil, nil, nil, tools.WithDeviceActions(calls, nil))
	call := tool.Call{ToolCall: llm.ToolCall{ID: "phone", Name: "voice.call_user", Arguments: `{"reason":"日程","content":"八点出发"}`}, Step: 1}
	start := time.Now()
	got := sqltest.Invoke(r, ctx, w, call)
	if !strings.Contains(got, `"status":"unreachable"`) || !strings.Contains(got, "八点出发") || time.Since(start) > time.Second {
		t.Fatalf("unreachable %s", got)
	}
	if recovered, ok, err := r.RecoverInterruptedEffect(ctx, w, call); err != nil || !ok || recovered != got {
		t.Fatal(recovered, ok, err)
	}
	opening := v.Opening{Reason: "日程", Content: "八点出发"}
	offer := func(key string) v.Incoming {
		c, created, err := s.OfferIncoming(ctx, w, key, opening, v.Ringing)
		sqltest.Require(t, err)
		if !created || time.Until(c.ExpiresAt) < 42*time.Second || time.Until(c.ExpiresAt) > 45*time.Second {
			t.Fatal(c)
		}
		return c
	}
	c := offer("one")
	if c.Status != v.Ringing || offer("busy").Status != v.Missed {
		t.Fatal("single ringing lock failed")
	}
	again, created, err := s.OfferIncoming(ctx, w, "one", opening, v.Ringing)
	sqltest.Require(t, err)
	if created || again.ID != c.ID {
		t.Fatal("duplicate offer")
	}
	if _, _, err = s.OfferIncoming(ctx, w, "one", v.Opening{Reason: "other"}, v.Ringing); !errors.Is(err, record.ErrConflict) {
		t.Fatal(err)
	}
	declined, err := calls.Decline(ctx, c.ID)
	sqltest.Require(t, err)
	if declined.Status != v.Declined {
		t.Fatal(declined)
	}
	if _, err = calls.Answer(ctx, c.ID, ""); !errors.Is(err, v.ErrConflict) {
		t.Fatal(err)
	}
	replay, err := calls.CallUser(ctx, w, "one", opening)
	sqltest.Require(t, err)
	if replay.Status != v.Declined {
		t.Fatal("terminal effect replayed")
	}
	c = offer("restart")
	sqltest.Require(t, s.RecoverIncoming(ctx))
	sqltest.Require(t, s.RecoverIncoming(ctx))
	restarted, err := calls.Lookup(ctx, c.ID)
	sqltest.Require(t, err)
	if restarted.Status != v.Cancelled {
		t.Fatal(restarted)
	}
	c = offer("expired")
	// Advance the stored deadline in the fixture's clock instead of sleeping 45s.
	_, err = s.Pool.ExecContext(ctx, `UPDATE voice_incoming_calls SET expires_at=utc_now() WHERE incoming_id=?`, c.ID)
	sqltest.Require(t, err)
	if _, err = calls.Answer(ctx, c.ID, ""); !errors.Is(err, v.ErrConflict) {
		t.Fatal(err)
	}
	expired, err := calls.Lookup(ctx, c.ID)
	sqltest.Require(t, err)
	if expired.Status != v.Missed {
		t.Fatal(expired)
	}
	updates, err := s.ActivityEvents(ctx, 0)
	sqltest.Require(t, err)
	n := 0
	for _, u := range updates {
		if strings.HasPrefix(u.Kind, "voice.") {
			n++
			if u.SessionID != w.SessionID || u.IncomingID == "" || u.ExpiresAt == "" || u.Status == "" {
				t.Fatal(u)
			}
		}
	}
	if n != 6 {
		t.Fatalf("want three offers and three settlements, got %d", n)
	}
}

func TestIncomingForegroundAndClaim(t *testing.T) {
	s, ctx, w := incomingWork(t)
	manager := realtime.NewManager(ctx, &realtime.RealtimeProvider{}, nil, nil)
	calls := &product.IncomingCalls{Store: s, Calls: manager}
	app := httptest.NewServer(server.New(s, server.Config{Voice: manager, Incoming: calls}))
	defer app.Close()
	const phone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
	key := [32]byte{7}
	_, err := s.RegisterIOSInstallation(ctx, phone, sha256.Sum256(key[:]), alarms.Authorized)
	sqltest.Require(t, err)
	request := func(method, path, body, token string) (int, []byte) {
		req, _ := http.NewRequestWithContext(ctx, method, app.URL+"/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-Sprout-Installation-Id", phone)
			req.Header.Set("X-Sprout-Installation-Token", token)
		} else if !strings.HasPrefix(path, "ios/") {
			req.Header.Set("Origin", app.URL)
		}
		resp, err := app.Client().Do(req)
		if err != nil {
			t.Error(err)
			return -1, nil
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	token := base64.RawURLEncoding.EncodeToString(key[:])
	route := "ios/installations/" + phone + "/voip-token"
	if code, _ := request("PUT", route, `{"deviceToken":"aabb"}`, ""); code != 401 {
		t.Fatal(code)
	}
	if code, b := request("PUT", route, `{"deviceToken":"aabb"}`, token); code != 200 || strings.Contains(string(b), "aabb") || !strings.Contains(string(b), `"providerConfigured":false`) {
		t.Fatal(code, string(b))
	}
	if code, _ := request("PUT", route, `{}`, token); code != 400 {
		t.Fatal(code)
	}
	if code, _ := request("PUT", route, `{"deviceToken":null}`, token); code != 200 {
		t.Fatal(code)
	}
	targets, err := s.VoIPTargets(ctx)
	sqltest.Require(t, err)
	if len(targets) != 0 {
		t.Fatal("token not cleared")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", app.URL+"/api/v1/activity/events?voice=1", nil)
	stream, err := app.Client().Do(req)
	sqltest.Require(t, err)
	defer stream.Body.Close()
	scanner := bufio.NewScanner(stream.Body)
	next := func(kind string) string {
		t.Helper()
		for scanner.Scan() {
			if scanner.Text() != "event: "+kind {
				continue
			}
			scanner.Scan()
			scanner.Scan()
			var data struct {
				ID string `json:"incomingId"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &data) != nil || data.ID == "" || strings.Contains(scanner.Text(), "私密") {
				t.Fatal(scanner.Text())
			}
			return data.ID
		}
		t.Fatal("no "+kind, scanner.Err())
		return ""
	}
	result := make(chan v.Incoming, 1)
	opening := v.Opening{Reason: "日程", Content: "私密要点"}
	go func() {
		c, err := calls.CallUser(ctx, w, "first", opening)
		if err != nil {
			t.Error(err)
		}
		result <- c
	}()
	id := next("voice.incoming")
	path := "voice/incoming/" + id
	if code, b := request("GET", path, "", token); code != 200 || strings.Contains(string(b), "私密") || !strings.Contains(string(b), "日程") {
		t.Fatal(code, string(b))
	}
	if code, _ := request("POST", path+"/answer", "", "bad"); code != 401 {
		t.Fatal(code)
	}
	type claim struct {
		code int
		body []byte
	}
	replies := make(chan claim, 2)
	for _, credential := range []string{"", token} {
		go func() { code, b := request("POST", path+"/answer", "", credential); replies <- claim{code, b} }()
	}
	first, second := <-replies, <-replies
	if first.code != 200 {
		first, second = second, first
	}
	var start v.StartResult
	if first.code != 200 || second.code != 409 || json.Unmarshal(first.body, &start) != nil || start.MediaToken == "" || start.Call.IncomingID != id || bytes.Contains(second.body, []byte(start.MediaToken)) {
		t.Fatalf("claims: %d and %d", first.code, second.code)
	}
	if next("voice.incoming_ended") != id {
		t.Fatal("wrong cancellation")
	}
	c := <-result
	if c.Status != v.Answered || c.CallID != start.Call.ID {
		t.Fatal(c)
	}
	if _, _, err := manager.Start(ctx, w.SessionID, v.StartRequest{ID: start.Call.ID}); !errors.Is(err, v.ErrConflict) {
		t.Fatal("ordinary dial leaked an answer ticket")
	}
	missed, err := calls.CallUser(ctx, w, "busy", opening)
	sqltest.Require(t, err)
	if missed.Status != v.Missed {
		t.Fatal(missed)
	}
	_, err = manager.End(w.SessionID, start.Call.ID)
	sqltest.Require(t, err)
	go func() {
		c, err := calls.CallUser(ctx, w, "second", opening)
		if err != nil {
			t.Error(err)
		}
		result <- c
	}()
	id = next("voice.incoming")
	if code, _ := request("POST", "voice/incoming/"+id+"/decline", "", ""); code != 200 {
		t.Fatal(code)
	}
	if (<-result).Status != v.Declined {
		t.Fatal("not declined")
	}
}

type fakeVoIP struct {
	mu    sync.Mutex
	sends map[byte]int
}

func (f *fakeVoIP) Send(ctx context.Context, r notificationsdata.Request) notificationsdata.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := r.Token[0]
	f.sends[n]++
	if n == 1 {
		return notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
	}
	return notificationsdata.Outcome{Kind: notificationsdata.Retry}
}

func TestIncomingFanoutAndInvalidation(t *testing.T) {
	s, ctx, w := incomingWork(t)
	push := &fakeVoIP{sends: map[byte]int{}}
	for i, id := range []string{"a0b1c2d3-e4f5-4678-9012-abcdef123456", "a0b1c2d3-e4f5-4678-9012-abcdef123457"} {
		_, err := s.RegisterIOSInstallation(ctx, id, [32]byte{1}, alarms.Authorized)
		sqltest.Require(t, err)
		sqltest.Require(t, s.SetVoIPToken(ctx, id, []byte{byte(i + 1)}))
	}
	calls := &product.IncomingCalls{Store: s, Calls: realtime.NewManager(ctx, &realtime.RealtimeProvider{}, nil, nil), Push: push}
	for range 2 {
		c, err := calls.CallUser(ctx, w, "fanout", v.Opening{Reason: "test", Content: "hello"})
		sqltest.Require(t, err)
		if c.Status != v.Unreachable {
			t.Fatal(c)
		}
	}
	targets, err := s.VoIPTargets(ctx)
	sqltest.Require(t, err)
	if len(targets) != 1 || targets[0].Token[0] != 2 || push.sends[1] != 1 || push.sends[2] != 2 {
		t.Fatal("unexpected retry or invalidation", len(targets), push.sends)
	}
}
