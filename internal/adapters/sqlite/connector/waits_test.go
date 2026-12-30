package connector_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/connectors"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestConnectReferenceAndResume(t *testing.T) {
	for _, which := range []string{"normal", "new input", "expired", "early", "queued", "thinking", "admitted", "appended"} {
		t.Run(which, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			c, err := connector.New()
			sqltest.Require(t, err)
			c, err = c.WithBuiltins(s, t.TempDir(), nil, nil, nil)
			sqltest.Require(t, err)
			session, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "连接测试"})
			sqltest.Require(t, err)
			const phone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
			_, err = s.RegisterIOSInstallation(ctx, phone, [32]byte{}, alarms.Authorized)
			sqltest.Require(t, err)
			req, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", DeviceBinding: workdata.DeviceBinding{InstallationID: phone}, Text: "查手机日历"})
			sqltest.Require(t, err)
			w, err := s.Claim(ctx, "connect", time.Minute)
			sqltest.Require(t, err)
			if req.ID != w.ID {
				t.Fatal("claim")
			}
			registry := toolspkg.New(s, nil, nil, nil, nil, c)
			call := tool.Call{ToolCall: llm.ToolCall{Name: "connector.connect", ID: "card", Arguments: `{"connector_id":"apple_calendar"}`}}
			for range 2 {
				result := sqltest.Invoke(registry, ctx, w, call)
				if !strings.Contains(result, "connector_connect") {
					t.Fatal(result)
				}
			}
			enable := func() {
				_, err := c.PutDeviceCapability(ctx, cc.DeviceCapability{Installation: phone, Capability: "calendar", Authorization: "authorized", Enabled: true})
				sqltest.Require(t, err)
				sqltest.Require(t, connectors.ResumeCards(ctx, s, c, nil))
			}
			if which == "early" {
				enable()
			}
			sqltest.Require(t, s.Finish(ctx, w, "点击下方连接日历", ""))
			history, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if len(history) != 2 || len(history[1].Cards) != 1 {
				t.Fatal(history)
			}
			raw, _ := json.Marshal(history[1].Cards[0])
			var ref map[string]string
			if json.Unmarshal(raw, &ref) != nil || len(ref) != 3 || ref["id"] != "apple_calendar" || ref["kind"] != "connector_connect" || ref["title"] != "连接日历" {
				t.Fatal(string(raw))
			}
			if which == "new input" {
				_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "换一个话题"})
				sqltest.Require(t, err)
			}
			if which == "expired" {
				_, err = s.Pool.ExecContext(ctx, "UPDATE connector_waits SET expires_at=utc_now()")
				sqltest.Require(t, err)
			}
			enable()
			enable()
			var n int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=?", w.ID).Scan(&n))
			if which == "expired" || which == "new input" {
				if n != 0 {
					t.Fatal("unexpected continuation")
				}
				return
			}
			if n != 1 {
				t.Fatal("continuation count", n)
			}
			if which == "queued" {
				_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "连上了，查日历"})
				sqltest.Require(t, err)
			}
			next, err := s.Claim(ctx, "next", time.Minute)
			sqltest.Require(t, err)
			if which == "queued" {
				if next.ParentID != "" || next.Text != "连上了，查日历" {
					t.Fatal("stale continuation was claimed", next.Submission)
				}
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=? AND status='cancelled'", w.ID).Scan(&n))
				if n != 1 {
					t.Fatal("queued continuation was not cancelled")
				}
				return
			}
			if next.ParentID != w.ID || next.Text != w.Text || next.InstallationID != phone || next.ConnectorContinuation != "日历" || !next.InteractiveChat() {
				t.Fatal("lost original request", next.Submission)
			}
			history, err = s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if len(history) != 2 {
				t.Fatal("extra user message")
			}
			switch which {
			case "thinking", "admitted":
				fixture := sqltest.RunFixture{Active: true, Messages: []agent.Item{agent.Text("user", next.Text)}}
				if which == "admitted" {
					fixture.Active = false
					fixture.Pending = []tool.Call{{Step: 1, ToolCall: llm.ToolCall{ID: "write", Name: "connector.invoke", Arguments: `{"command":"create_event","connector_id":"apple_calendar"}`}}}
					fixture.BeginTool("write", true)
				}
				sqltest.Require(t, sqltest.RecordTrace(s, ctx, next, fixture))
				explicit, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "连上了，查日历"})
				sqltest.Require(t, err)
				if which == "admitted" {
					sqltest.Require(t, s.Renew(ctx, next, time.Minute))
					return
				}
				if err := s.Finish(ctx, next, "过期答复", ""); !errors.Is(err, job.ErrLease) {
					t.Fatal("stale worker can reply", err)
				}
				next, err = s.Claim(ctx, "explicit", time.Minute)
				sqltest.Require(t, err)
				if next.ID != explicit.ID {
					t.Fatal("explicit request lost")
				}
			case "appended":
				_, err = s.SubmitWorkInput(ctx, session.ID, next.ID, "more", "只看明天")
				sqltest.Require(t, err)
				sqltest.Require(t, s.Renew(ctx, next, time.Minute))
				return
			}
			sqltest.Require(t, s.Finish(ctx, next, "日程结果", ""))
			enable()
			history, err = s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			want := 3
			if which == "thinking" {
				want++
			}
			if len(history) != want || history[len(history)-1].Text != "日程结果" {
				t.Fatal("unexpected message count or reply", history)
			}
			if _, err := s.Claim(ctx, "again", time.Minute); !errors.Is(err, job.ErrNoWork) {
				t.Fatal("unexpected extra work", err)
			}
		})
	}
}

func TestServiceConnectionCardsAndSingleResume(t *testing.T) {
	for _, id := range []string{"weread", "netease_music", "mail", "kuaidi100", "ctrip"} {
		t.Run(id, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			c, e := connector.New()
			sqltest.Require(t, e)
			c, e = c.WithBuiltins(s, t.TempDir(), nil, nil, nil)
			sqltest.Require(t, e)
			session, e := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "隔离连接"})
			sqltest.Require(t, e)
			_, e = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "查看服务"})
			sqltest.Require(t, e)
			work, e := s.Claim(ctx, "connect", time.Minute)
			sqltest.Require(t, e)
			r := toolspkg.New(s, nil, nil, nil, nil, c)
			call := tool.Call{ToolCall: llm.ToolCall{Name: "connector.connect", ID: "card", Arguments: `{"connector_id":"` + id + `"}`}}
			result := sqltest.Invoke(r, ctx, work, call)
			if !strings.Contains(result, "connector_connect") {
				t.Fatal(result)
			}
			sqltest.Require(t, s.Finish(ctx, work, "请点击连接卡片", ""))
			messages, e := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, e)
			if len(messages) != 2 || len(messages[1].Cards) != 1 || messages[1].Cards[0].ID != id {
				t.Fatal("missing connection card")
			}
			sqltest.Require(t, connectors.ResumeCards(ctx, s, c, nil))
			if id == "kuaidi100" {
				_, e = c.SetCredential(ctx, id, cc.CredentialInput{Fields: map[string]string{"code": "fixture-code"}})
				sqltest.Require(t, e)
				for range 2 {
					sqltest.Require(t, connectors.ResumeCards(ctx, s, c, nil))
				}
			} else {
				// Isolate the post-login edge without credentials, network, or a device.
				entry, e := c.Get(ctx, id)
				sqltest.Require(t, e)
				entry.State = cc.Connected
				for range 2 {
					sqltest.Require(t, connectors.ResumeCards(ctx, s, connectedDirectory{c, entry}, nil))
				}
			}
			var n int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=?", work.ID).Scan(&n))
			if n != 1 {
				t.Fatal("continuation count", n)
			}
		})
	}
}

type connectedDirectory struct {
	*connector.Catalog
	entry cc.Entry
}

func (d connectedDirectory) Get(ctx context.Context, id string) (cc.Entry, error) {
	if id == d.entry.ID {
		return d.entry, nil
	}
	return d.Catalog.Get(ctx, id)
}

func TestModelSetupResume(t *testing.T) {
	for _, mode := range []string{"ready", "expired", "superseded", "cancel queued"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "配置"})
			sqltest.Require(t, err)
			submit := func(text string) {
				_, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: text})
				sqltest.Require(t, err)
			}
			submit("帮我配好图片")
			work, err := s.Claim(ctx, "model", time.Minute)
			sqltest.Require(t, err)
			sqltest.Require(t, s.WaitForConnector(ctx, work, "model:image", "图片"))
			sqltest.Require(t, s.WaitForConnector(ctx, work, "model:image", "图片"))
			sqltest.Require(t, s.WaitForConnector(ctx, work, "model:video", "视频"))
			check := func() {
				sqltest.Require(t, connectors.ResumeCards(ctx, s, nil, func(_ context.Context, id string) bool { return id == "image" || id == "video" }))
			}
			check()
			sqltest.Require(t, s.Finish(ctx, work, "请在下方配置", ""))
			history, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if len(history) != 2 || len(history[1].Cards) != 2 {
				t.Fatal(history)
			}
			raw, _ := json.Marshal(history[1].Cards[0])
			var ref map[string]string
			if json.Unmarshal(raw, &ref) != nil || len(ref) != 3 || ref["kind"] != "model_setup" || ref["id"] != "image" || ref["title"] != "图片" {
				t.Fatal(string(raw))
			}
			if mode == "expired" {
				_, err = s.Pool.ExecContext(ctx, "UPDATE connector_waits SET expires_at=utc_now()")
				sqltest.Require(t, err)
			}
			if mode == "superseded" {
				submit("换个话题")
			}
			check()
			check()
			var n int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=?", work.ID).Scan(&n))
			if mode == "expired" || mode == "superseded" {
				if n != 0 {
					t.Fatal(n)
				}
				return
			}
			if n != 1 {
				t.Fatal(n)
			}
			if mode == "cancel queued" {
				submit("新需求")
			}
			next, err := s.Claim(ctx, "next", time.Minute)
			sqltest.Require(t, err)
			if mode == "cancel queued" {
				if next.ParentID != "" || next.Text != "新需求" {
					t.Fatal(next.Submission)
				}
				return
			}
			if next.ParentID != work.ID || next.Text != work.Text || !strings.HasPrefix(next.ConnectorContinuation, "model:") {
				t.Fatal(next.Submission)
			}
		})
	}
}
