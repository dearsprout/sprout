package activity_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	server "github.com/dearsprout/sprout/internal/transport/http"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	activitystore "github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func (f *activityHTTPFixture) panelStream(t *testing.T, after int64) (func(string) server.ActivityUpdate, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", f.app.URL+"/api/v1/activity/events?afterSeq=0", nil)
	sqltest.Require(t, err)
	req.Header.Set("Last-Event-ID", strconv.FormatInt(after, 10))
	res, err := f.app.Client().Do(req)
	sqltest.Require(t, err)
	closeStream := func() { cancel(); res.Body.Close() }
	t.Cleanup(closeStream)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	scanner := bufio.NewScanner(res.Body)
	return func(want string) server.ActivityUpdate {
		t.Helper()
		var name, id string
		for scanner.Scan() {
			field, value, ok := strings.Cut(scanner.Text(), ": ")
			if !ok {
				continue
			}
			switch field {
			case "event":
				name = value
			case "id":
				id = value
			case "data":
				var u server.ActivityUpdate
				sqltest.Require(t, json.Unmarshal([]byte(value), &u))
				if u.Kind != want || name != want || id != strconv.FormatInt(u.Seq, 10) || u.Seq <= after || u.SessionID == "" || (u.ActivityDelta != nil) != (want == "activity.updated") {
					t.Fatalf("after %d want %s, got %s %s %s", after, want, name, id, value)
				}
				after = u.Seq
				return u
			}
		}
		t.Fatalf("missing %s: %v", want, scanner.Err())
		return server.ActivityUpdate{}
	}, closeStream
}

func (f *activityHTTPFixture) project(t *testing.T, id string) {
	t.Helper()
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		snapshot, err := activitystore.ReadActivitySource(f.ctx, tx, id)
		if err != nil {
			return err
		}
		return activitystore.ProjectActivity(f.ctx, tx, snapshot)
	}))
}

func TestPanelMixedPagesRenameArchiveDeleteAndReplay(t *testing.T) {
	f := newActivityHTTP(t)
	side, err := f.s.CreateSession(f.ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "周末计划"})
	sqltest.Require(t, err)
	app, err := f.s.CreateSession(f.ctx, chat.SessionInput{Kind: chat.SessionApp, Title: "读书清单"})
	sqltest.Require(t, err)
	var snapshot server.ActivityList
	f.request(t, "GET", "/api/v1/activity", nil, 200, &snapshot)
	rooms := []chat.Session{{ID: f.sid, Title: "activity fixture", Kind: chat.SessionChat}, side, app}
	ids := []string{f.w.ID}
	at := time.Date(2026, 12, 1, 11, 0, 0, 100, time.UTC)
	for i, room := range rooms {
		if i != 0 {
			w, err := f.s.Submit(f.ctx, work.Submission{SessionID: room.ID, Kind: "chat", Text: "准备材料"})
			sqltest.Require(t, err)
			ids = append(ids, w.ID)
		}
		_, err = f.s.Pool.ExecContext(f.ctx, "UPDATE work_items SET created_at=? WHERE work_id=?", common.TimeBind(at), ids[i])
		sqltest.Require(t, err)
		f.project(t, ids[i])
	}
	next, disconnect := f.panelStream(t, snapshot.Seq)
	first := next("activity.updated")
	if first.SessionID != f.sid || first.ActivityID != f.w.ID || first.SessionKind != "chat" {
		t.Fatal(first)
	}
	disconnect()
	next, disconnect = f.panelStream(t, first.Seq)
	for i := 1; i < len(rooms); i++ {
		u := next("activity.updated")
		if u.SessionID != rooms[i].ID || u.ActivityID != ids[i] || u.SessionKind != string(rooms[i].Kind) || u.SessionTitle != rooms[i].Title {
			t.Fatal(u)
		}
	}
	disconnect()
	ordered := slices.Clone(ids)
	slices.Sort(ordered)
	slices.Reverse(ordered)
	var cursor string
	for i, id := range ordered {
		var page server.ActivityList
		f.request(t, "GET", "/api/v1/activity?limit=1&cursor="+cursor, nil, 200, &page)
		if len(page.Activities) != 1 || page.Activities[0].ID != id || (page.NextCursor == "") != (i == 2) {
			t.Fatal(i, page)
		}
		room := rooms[slices.Index(ids, id)]
		r := page.Activities[0]
		if r.SessionTitle != room.Title || r.SessionID != room.ID || r.SessionKind != string(room.Kind) {
			t.Fatal(r)
		}
		cursor = page.NextCursor

	}
	var stopped server.ActivityRecord
	f.request(t, "POST", "/api/v1/activity/"+ids[1]+"/status", map[string]string{"status": "stop"}, 200, &stopped)
	if stopped.SessionID != side.ID || stopped.Details.Thread.FinishStatus != "cancelled" {
		t.Fatal(stopped)
	}
	for i, room := range rooms {
		_, err = f.s.Pool.ExecContext(f.ctx, `INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,status,created_at,expires_at,category,scope_id)
 VALUES(?1,?2,?3,'fixture',lower(hex(zeroblob(32))),'process.exec','local','ls','denied','2026-01-01',utc_now(),'exec','exec')`, fmt.Sprint("a", i), room.ID, ids[i])
		sqltest.Require(t, err)
		_, err = f.s.CreateBrowserRun(f.ctx, browser.Run{ID: "same", SessionID: room.ID, Status: browser.Closed, Controller: browser.None, Title: "浏览", ExpiresAt: at})
		sqltest.Require(t, err)
	}
	beforeRename, err := f.s.BrowserHistory(f.ctx, "", 1)
	sqltest.Require(t, err)
	title, archived := "周末新计划", true
	_, err = f.s.ChangeSession(f.ctx, side.ID, chat.SessionChange{Title: &title})
	sqltest.Require(t, err)
	_, err = f.s.ChangeSession(f.ctx, side.ID, chat.SessionChange{Archived: &archived})
	sqltest.Require(t, err)
	next, disconnect = f.panelStream(t, beforeRename.Seq)
	if u := next("session.renamed"); u.SessionID != side.ID || u.SessionTitle != title || u.SessionKind != "side_chat" {
		t.Fatal(u)
	}
	if u := next("session.archive_changed"); u.SessionID != side.ID {
		t.Fatal(u)
	}
	disconnect()
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+ids[1], nil, 200, &detail)
	if detail.SessionTitle != title {
		t.Fatal(detail)
	}
	f.request(t, "GET", "/api/v1/activity", nil, 200, &snapshot)
	if len(snapshot.Activities) != 3 {
		t.Fatal(snapshot)
	}
	cursor = ""
	for i := 2; i >= 0; i-- {
		var page p.ApprovalList
		f.request(t, "GET", "/api/v1/approvals?limit=1&cursor="+cursor, nil, 200, &page)
		if len(page.Recent) != 1 || page.Recent[0].SessionID != rooms[i].ID || page.Recent[0].SessionKind != string(rooms[i].Kind) || (i == 1 && page.Recent[0].SessionTitle != title) || (page.NextCursor == "") != (i == 0) || page.Seq != snapshot.Seq {
			t.Fatal(page)
		}
		cursor = page.NextCursor
	}
	cursor = ""
	seen := map[string]bool{}
	for range rooms {
		var page browserdata.BrowserHistory
		f.request(t, "GET", "/api/v1/browser/runs?limit=1&cursor="+cursor, nil, 200, &page)
		if len(page.Runs) != 1 || page.Seq != snapshot.Seq {
			t.Fatal(page)
		}
		r := page.Runs[0]
		if seen[r.SessionID] || r.ID != "same" || (r.SessionID == side.ID && (!r.SessionArchived || r.SessionTitle != title || r.SessionKind != "side_chat")) || (r.SessionID == app.ID && (r.SessionKind != "app" || r.SessionTitle != app.Title)) {
			t.Fatal(r)
		}
		seen[r.SessionID] = true
		cursor = page.NextCursor
	}
	if cursor != "" || !seen[side.ID] {
		t.Fatal(seen)
	}
	// The last cursor belongs to the session we delete. Its row will cascade.
	sqltest.Require(t, f.s.DeleteSession(f.ctx, side.ID))
	next, disconnect = f.panelStream(t, snapshot.Seq)
	defer disconnect()
	gone := next("session.deleted")
	if gone.SessionID != side.ID || gone.SessionTitle != "" {
		t.Fatal(gone)
	}
	f.request(t, "GET", "/api/v1/activity/"+ids[1], nil, 404, nil)
	f.request(t, "GET", "/api/v1/activity", nil, 200, &snapshot)
	var approvals p.ApprovalList
	var history browserdata.BrowserHistory
	f.request(t, "GET", "/api/v1/approvals", nil, 200, &approvals)
	f.request(t, "GET", "/api/v1/browser/runs", nil, 200, &history)
	if len(snapshot.Activities) != 2 || len(approvals.Recent) != 2 || len(history.Runs) != 2 || snapshot.Seq != gone.Seq || approvals.Seq != gone.Seq || history.Seq != gone.Seq {
		t.Fatal(snapshot, approvals, history)
	}
	events, err := f.s.ActivityEvents(f.ctx, 0)
	sqltest.Require(t, err)
	for _, u := range events {
		if u.SessionID == side.ID && u.Kind != "session.deleted" {
			t.Fatalf("deleted owner replayed: %+v", u)
		}
	}
}

func TestPanelApprovalUpdatesAreHintsAndDecisionStaysScoped(t *testing.T) {
	f := newActivityHTTP(t)
	side, err := f.s.CreateSession(f.ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "旁聊"})
	sqltest.Require(t, err)
	var initial p.ApprovalList
	f.request(t, "GET", "/api/v1/approvals", nil, 200, &initial)
	action := p.Action{Key: "1:cmd", Category: p.Exec, Name: "process.exec", Origin: "local", ScopeID: "exec", Summary: "查看目录", Sensitive: true, Digest: sha256.Sum256([]byte("binding"))}
	status, err := sqltest.Authorize(f.ctx, f.s, f.w, action)
	sqltest.Require(t, err)
	if status != p.AskUser {
		t.Fatal(status)
	}
	var cards p.ApprovalList
	f.request(t, "GET", "/api/v1/approvals", nil, 200, &cards)
	if len(cards.Pending) != 1 || cards.Pending[0].SessionKind != "chat" || cards.Pending[0].SessionTitle != "activity fixture" {
		t.Fatal(cards)
	}
	card := cards.Pending[0]
	next, disconnect := f.panelStream(t, initial.Seq)
	defer disconnect()
	check := func() {
		t.Helper()
		u := next("approval.updated")
		if u.SessionID != f.sid || u.ApprovalID != card.ID || u.SessionTitle != "" {
			t.Fatal(u)
		}
	}
	check()
	task, err := f.s.ClaimActivityMonitor(f.ctx, time.Minute)
	sqltest.Require(t, err)
	if task.Kind != data.ApprovalSummary {
		t.Fatal(task.Kind)
	}
	sqltest.Require(t, f.s.FinishActivityMonitor(f.ctx, task, &data.Summary{Header: data.Header{Title: "查看目录"}, Explanation: "确认有哪些文件。"}))
	check()
	f.request(t, "GET", "/api/v1/approvals", nil, 200, &cards)
	if cards.Pending[0].Revision != card.Revision || cards.Pending[0].Explanation == "" {
		t.Fatal(cards)
	}
	var other p.ApprovalList
	f.request(t, "GET", "/api/v1/approvals?sessionId="+side.ID, nil, 200, &other)
	state, err := f.s.AssistantStatus(f.ctx, side.ID)
	sqltest.Require(t, err)
	events, err := f.s.Events(f.ctx, side.ID, 0, 100)
	sqltest.Require(t, err)
	if len(other.Pending) != 0 || state.AwaitingApprovalCount != 0 || len(events) != 0 {
		t.Fatal(other, state, events)
	}
	path := "/api/v1/approvals/" + card.ID + "/decision"
	decision := p.Decision{Revision: card.Revision, Decision: p.Deny}
	f.request(t, "POST", path, decision, 400, nil)
	decision.SessionID = side.ID
	f.request(t, "POST", path, decision, 404, nil)
	decision.SessionID = f.sid
	f.request(t, "POST", path, decision, 200, nil)
	check()
	var page browserdata.BrowserHistory
	f.request(t, "GET", "/api/v1/browser/runs", nil, 200, &page)
	run, err := f.s.CreateBrowserRun(f.ctx, browser.Run{ID: "window", SessionID: side.ID, Status: browser.Starting, Controller: browser.User, Title: "网页", ExpiresAt: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	if u := next("browser.updated"); u.SessionID != side.ID || u.RunID != run.ID || u.Seq <= page.Seq {
		t.Fatal(u)
	}
	run.Status = browser.Ready
	_, err = f.s.UpdateBrowserRun(f.ctx, run)
	sqltest.Require(t, err)
	if u := next("browser.updated"); u.RunID != run.ID {
		t.Fatal(u)
	}
}

func TestPanelExpiryNotificationIsDurableAndDoesNotDecide(t *testing.T) {
	f := newActivityHTTP(t)
	_, err := f.s.Pool.ExecContext(f.ctx, `INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,expires_at,category,scope_id)
 VALUES('exp',?1,?2,'k',lower(hex(zeroblob(32))),'process.exec','local','ls',?3,'exec','exec')`, f.sid, f.w.ID, common.TimeBind(time.Now().Add(400*time.Millisecond)))
	sqltest.Require(t, err)
	page, err := f.s.Approvals(f.ctx, "", "", 1)
	sqltest.Require(t, err)
	if len(page.Pending) != 1 {
		t.Fatal(page)
	}
	next, disconnect := f.panelStream(t, page.Seq)
	defer disconnect()
	u := next("approval.updated")
	if u.ApprovalID != "exp" {
		t.Fatal(u)
	}
	after, err := f.s.Approvals(f.ctx, "", "", 1)
	sqltest.Require(t, err)
	if len(after.Pending) != 0 || len(after.Recent) != 1 || after.Recent[0].Status != p.Expired || after.Recent[0].Revision != 1 || after.Recent[0].Decision != "" {
		t.Fatal(after)
	}
	replay, err := f.s.ActivityEvents(f.ctx, page.Seq)
	sqltest.Require(t, err)
	if len(replay) != 1 || replay[0].Seq != u.Seq {
		t.Fatal(replay)
	}
}

func TestPanelSnapshotAndConcurrentCommitsAcrossReplayPages(t *testing.T) {
	f := newActivityHTTP(t)
	side, err := f.s.CreateSession(f.ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "周末计划"})
	sqltest.Require(t, err)
	start := make(chan struct{})
	var ready, writers sync.WaitGroup
	ready.Add(2)
	errs := make(chan error, 2)
	for _, sid := range []string{side.ID, f.sid} {
		writers.Go(func() {
			for i := range 70 {
				if i == 1 {
					ready.Done()
					<-start
				}
				_, err := f.s.CreateBrowserRun(f.ctx, browser.Run{ID: strconv.Itoa(i), SessionID: sid, Status: browser.Closed, Controller: browser.None, Title: "浏览", ExpiresAt: time.Now()})
				if err != nil {
					if i == 0 {
						ready.Done()
					}
					errs <- err
					return
				}
			}
		})
	}
	ready.Wait()
	close(start)
	first, err := f.s.BrowserHistory(f.ctx, "", 100)
	sqltest.Require(t, err)
	writers.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if first.Seq < 2 || min(int(first.Seq), 100) != len(first.Runs) {
		t.Fatalf("torn snapshot: seq=%d rows=%d", first.Seq, len(first.Runs))
	}
	seen := map[string]bool{}
	after := int64(0)
	for {
		updates, err := f.s.ActivityEvents(f.ctx, after)
		sqltest.Require(t, err)
		if len(updates) == 0 {
			break
		}
		for _, u := range updates {
			key := u.SessionID + "/" + u.RunID
			if u.Seq <= after || u.Kind != "browser.updated" || seen[key] {
				t.Fatal(u)
			}
			seen[key] = true
			after = u.Seq
		}
	}
	if len(seen) != 140 {
		t.Fatalf("got %d committed events", len(seen))
	}
}

func TestPanelPendingIsCompleteAndBrowserCursorCrossesActiveBoundary(t *testing.T) {
	f := newActivityHTTP(t)
	_, err := f.s.Pool.ExecContext(f.ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<101)
 INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,expires_at,category,scope_id)
 SELECT printf('%03d',i),?1,?2,'k:'||i,lower(hex(zeroblob(32))),'process.exec','local','ls','2099-01-01','exec','exec' FROM n`, f.sid, f.w.ID)
	sqltest.Require(t, err)
	page, err := f.s.Approvals(f.ctx, "", "", 1)
	sqltest.Require(t, err)
	if len(page.Pending) != 101 || len(page.Recent) != 0 || page.NextCursor != "" {
		t.Fatal("pending items were truncated or mixed into history")
	}
	for _, run := range []browser.Run{
		{ID: "live", Status: browser.Ready, Controller: browser.User},
		{ID: "ended", Status: browser.Closed, Controller: browser.None},
	} {
		run.SessionID = f.sid
		run.ExpiresAt = time.Now().Add(time.Minute)
		_, err = f.s.CreateBrowserRun(f.ctx, run)
		sqltest.Require(t, err)
	}
	first, err := f.s.BrowserHistory(f.ctx, "", 1)
	sqltest.Require(t, err)
	if len(first.Runs) != 1 || first.Runs[0].ID != "live" || first.NextCursor == "" {
		t.Fatal(first)
	}
	last, err := f.s.BrowserHistory(f.ctx, first.NextCursor, 1)
	sqltest.Require(t, err)
	if len(last.Runs) != 1 || last.Runs[0].ID != "ended" || last.NextCursor != "" {
		t.Fatal(last)
	}
}
