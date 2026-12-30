package activity_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestApprovalExplanationDoesNotRaceDecision(t *testing.T) {
	for _, first := range []string{"explanation", "decision"} {
		t.Run(first, func(t *testing.T) {
			f := newActivityHTTP(t)
			sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
				if err := transaction.AppendEvent(f.ctx, tx, f.sid, f.w.ID, "message.created", "请查看本机磁盘", "user", nil); err != nil {
					return err
				}
				return transaction.AppendEvent(f.ctx, tx, f.sid, f.w.ID, "message.created", "assistant-only-rationale", "assistant", nil)
			}))
			action := p.Action{Key: "1:cmd", Category: p.Exec, Name: "process.exec", Origin: "local", ScopeID: "exec", Summary: "SECRET=private df -h /", Sensitive: true, Digest: sha256.Sum256([]byte("binding"))}
			status, err := sqltest.Authorize(f.ctx, f.s, f.w, action)
			sqltest.Require(t, err)
			if status != p.AskUser {
				t.Fatal(status)
			}
			var list p.ApprovalList
			approvals := "/api/v1/approvals?sessionId=" + f.sid
			body := f.request(t, "GET", approvals, nil, 200, &list)
			if len(list.Pending) != 1 || bytes.Contains(body, []byte(`"title"`)) || bytes.Contains(body, []byte(`"explanation"`)) {
				t.Fatal(string(body))
			}
			card := list.Pending[0]
			// A client subscribing after the first card must not receive a
			// second notification when the summary lands while still pending.
			_, err = f.s.Pool.ExecContext(f.ctx, `INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,is_enabled)
				VALUES('late-browser','https://push.example.org/fixture',x'7b7d',1)`)
			sqltest.Require(t, err)
			sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
				return transaction.AppendEvent(f.ctx, tx, f.sid, f.w.ID, "message.created", "later-user-request", "user", nil)
			}))
			const title = "查看磁盘空间"
			const why = "检查本机还剩多少可用空间。"
			entered, release := make(chan struct{}), make(chan struct{})
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []struct{ Role, Content string }
					Tools    []json.RawMessage
				}
				if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
					t.Error(err)
					return
				}
				text := req.Messages[len(req.Messages)-1].Content
				var input map[string]string
				if json.Unmarshal([]byte(text), &input) != nil || len(input) != 5 || input["category"] != "exec" || input["summary"] != "SECRET=[redacted] df -h /" || input["request"] != "请查看本机磁盘" || strings.Contains(text, "assistant-only") || len(req.Tools) != 0 || !strings.Contains(req.Messages[0].Content, "撰写标题和用途说明") {
					t.Error("unexpected observation", text)
				}
				close(entered)
				<-release
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": `{"title":"` + title + `","explanation":"` + why + `"}`}}}})
			}))
			defer provider.Close()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			f.rt = sqltest.NewRuntime(f.s, inference.Config{Endpoint: provider.URL, Model: "monitor"}, nil, nil, nil, nil)
			done := make(chan error, 1)
			go func() {
				done <- f.rt.MonitorActivityOnce(f.ctx, func(context.Context, string) (string, error) { return "monitor", nil })
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("no inference: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("inference not started")
			}
			finish := func() { unblock(); sqltest.Require(t, <-done) }
			decide := func() {
				var result p.Approval
				f.request(t, "POST", "/api/v1/approvals/"+card.ID+"/decision", p.Decision{SessionID: f.sid, Revision: card.Revision, Decision: p.AllowOnce}, 200, &result)
				if result.Status != p.Approved || result.Revision != card.Revision+1 || (result.Title == title) != (first == "explanation") {
					t.Error(result)
				}
			}
			if first == "decision" {
				decide()
				finish()
			} else {
				finish()
				before, err := f.s.GetApproval(f.ctx, f.sid, card.ID)
				sqltest.Require(t, err)
				if before.Title != title || before.Explanation != why || before.Revision != card.Revision || before.UpdatedAt != card.UpdatedAt || before.Summary != action.Summary {
					t.Fatal(before)
				}
				decide()
			}
			f.request(t, "GET", approvals, nil, 200, &list)
			if len(list.Recent) != 1 || list.Recent[0].Title != title || list.Recent[0].Explanation != why {
				t.Fatal(list)
			}
			var event p.Approval
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT payload_json->'data' FROM chat_events WHERE event_name='approval.updated' ORDER BY event_seq DESC LIMIT 1`).Scan(common.JsonInto(&event)))
			if event.Title != title || event.Explanation != why || event.Status != p.Approved || event.Revision != card.Revision+1 {
				t.Fatal(event)
			}
			var pushes int
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM web_push_deliveries WHERE approval_id=?`, card.ID).Scan(&pushes))
			if pushes != 0 {
				t.Fatal("explanation enqueued a notification")
			}
			if next, err := f.s.ClaimActivityMonitor(f.ctx, time.Minute); err == nil && next.Kind == data.ApprovalSummary {
				t.Fatal("duplicate", next)
			}
		})
	}
}
