package goals_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestGoalLastEventProjection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	request := func(method, path, body string, status int, result any) {
		t.Helper()
		response := sqltest.ReadingRequest(ctx, api, method, path, body)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), result))
	}
	createSession := func(title string) chatdata.Session {
		t.Helper()
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: title})
		sqltest.Require(t, err)
		return session
	}
	before, err := s.OwnerGoalSnapshot(ctx)
	sqltest.Require(t, err)
	cursor := before.Revision
	confirmEvent := func(item goalsdata.Goal, sessionID, change string) goalsdata.OwnerEvent {
		t.Helper()
		events, err := s.OwnerGoalEvents(ctx, cursor)
		sqltest.Require(t, err)
		if len(events) != 1 || events[0].SessionID != sessionID || events[0].GoalID != item.ID || events[0].Change != change {
			t.Fatalf("unexpected goal events following %d: %+v", cursor, events)
		}
		event := events[0]
		if item.LastEventAt == nil || !item.LastEventAt.Equal(event.At) {
			t.Fatalf("%s %s lastEventAt = %v, want persisted event time %v", sessionID, item.ID, item.LastEventAt, event.At)
		}
		cursor = event.Seq
		return event
	}
	assertNoGoalEvent := func() {
		t.Helper()
		events, err := s.OwnerGoalEvents(ctx, cursor)
		sqltest.Require(t, err)
		if len(events) != 0 {
			t.Fatalf("idempotent call added events: %+v", events)
		}
	}
	goalPath := func(sessionID string) string { return "/api/v1/sessions/" + sessionID + "/goals" }
	owner := createSession("目标日期")
	other := createSession("同目标 ID 的旁聊")
	var completed goalsdata.Goal
	request(http.MethodPost, goalPath(owner.ID), `{"body":"完成调研"}`, http.StatusCreated, &completed)
	confirmEvent(completed, owner.ID, "created")
	request(http.MethodPatch, goalPath(owner.ID)+"/"+completed.ID, fmt.Sprintf(`{"revision":%d,"status":"completed"}`, completed.Revision), http.StatusOK, &completed)
	completedEvent := confirmEvent(completed, owner.ID, "updated")
	shared := recorderr.NewID()
	body := fmt.Sprintf(`{"id":%q,"body":"数据收集"}`, shared)
	var first, second goalsdata.Goal
	request(http.MethodPost, goalPath(owner.ID), body, http.StatusCreated, &first)
	opened := confirmEvent(first, owner.ID, "created")
	var replay goalsdata.Goal
	request(http.MethodPost, goalPath(owner.ID), body, http.StatusCreated, &replay)
	if replay.LastEventAt == nil || !replay.LastEventAt.Equal(opened.At) {
		t.Fatalf("create replay lastEventAt = %v, want %v", replay.LastEventAt, opened.At)
	}
	assertNoGoalEvent()
	request(http.MethodPost, goalPath(other.ID), body, http.StatusCreated, &second)
	otherEvent := confirmEvent(second, other.ID, "created")
	tracker, err := s.CreateTrackingGoal(ctx, owner.ID, goalsdata.Creation{Body: "跟进数据"}, "follow-data")
	sqltest.Require(t, err)
	trackEvent := confirmEvent(tracker, owner.ID, "created")

	path := goalPath(owner.ID) + "/" + shared
	var updated goalsdata.Goal
	for _, status := range []string{goalsdata.Completed, goalsdata.Active} {
		request(http.MethodPatch, path, fmt.Sprintf(`{"revision":%d,"status":%q}`, first.Revision, status), http.StatusOK, &updated)
		confirmEvent(updated, owner.ID, "updated")
		first = updated
	}
	request(http.MethodPatch, path, fmt.Sprintf(`{"revision":%d,"title":"更新标题"}`, first.Revision), http.StatusOK, &updated)
	confirmEvent(updated, owner.ID, "updated")
	entryID := recorderr.NewID()
	_, err = s.AppendGoalEntry(ctx, owner.ID, shared, entryID, "进展记录")
	sqltest.Require(t, err)
	detail, err := s.Goal(ctx, owner.ID, shared)
	sqltest.Require(t, err)
	if event := confirmEvent(detail, owner.ID, "progress_added"); event.EntryID != entryID {
		t.Fatalf("progress event has wrong entry: %+v", event)
	}
	_, err = s.AppendGoalEntry(ctx, owner.ID, shared, entryID, "进展记录")
	sqltest.Require(t, err)
	assertNoGoalEvent()

	// Event sequence is authoritative even when wall-clock times arrive out of order.
	latest := time.Date(2025, 2, 10, 8, 30, 0, 0, time.UTC)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		data, err := json.Marshal(transaction.GoalUpdate{GoalID: shared, Change: "updated"})
		if err != nil {
			return err
		}
		for _, at := range []time.Time{latest.Add(time.Hour), latest, latest.Add(2 * time.Hour)} {
			if err := transaction.AppendEventAt(ctx, tx, owner.ID, "", "goal.updated", "", "", data, "", at); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE chat_events SET visibility='hidden'
			WHERE event_seq=(SELECT max(event_seq) FROM session_events WHERE session_id=?1)`, owner.ID)
		if err != nil {
			return err
		}
		return transaction.AppendEventAt(ctx, tx, owner.ID, "", "goal.unrelated", "", "", data, "", latest.Add(3*time.Hour))
	}))

	assertDate := func(label string, item goalsdata.Goal, at time.Time) {
		t.Helper()
		if item.LastEventAt == nil || !item.LastEventAt.Equal(at) {
			t.Fatalf("%s lastEventAt = %v, want %v", label, item.LastEventAt, at)
		}
	}
	var scoped goalsdata.Snapshot
	request(http.MethodGet, goalPath(owner.ID)+"/snapshot", "", http.StatusOK, &scoped)
	if len(scoped.Goals) != 2 || len(scoped.Tracking) != 1 {
		t.Fatalf("unexpected scoped groups: %+v", scoped)
	}
	for _, item := range scoped.Goals {
		if item.ID == shared {
			assertDate("scoped ordinary goal", item, latest)
		} else {
			assertDate("scoped completed goal", item, completedEvent.At)
		}
	}
	assertDate("scoped tracking", scoped.Tracking[0], trackEvent.At)
	ordinary, err := s.Goals(ctx, owner.ID)
	sqltest.Require(t, err)
	if len(ordinary) != 2 || ordinary[0].ID != shared || ordinary[1].ID != completed.ID {
		t.Fatalf("existing goal list ordering changed: %+v", ordinary)
	}
	assertDate("ordinary list", ordinary[0], latest)
	tracking, err := s.TrackingGoals(ctx, owner.ID)
	sqltest.Require(t, err)
	if len(tracking) != 1 || tracking[0].ID != tracker.ID {
		t.Fatalf("existing tracking list changed: %+v", tracking)
	}
	assertDate("tracking list", tracking[0], trackEvent.At)

	archive := true
	_, err = s.ChangeSession(ctx, other.ID, chatdata.SessionChange{Archived: &archive})
	sqltest.Require(t, err)
	var directory goalsdata.OwnerSnapshot
	request(http.MethodGet, "/api/v1/goals/snapshot", "", http.StatusOK, &directory)
	byOrigin := map[[2]string]goalsdata.Goal{}
	for _, list := range [][]goalsdata.OwnedGoal{directory.Goals, directory.Tracking} {
		for _, item := range list {
			byOrigin[[2]string{item.SessionID, item.ID}] = item.Goal
		}
	}
	assertDate("owner ordinary goal", byOrigin[[2]string{owner.ID, shared}], latest)
	assertDate("same ID from archived origin", byOrigin[[2]string{other.ID, shared}], otherEvent.At)
	assertDate("owner tracking", byOrigin[[2]string{owner.ID, tracker.ID}], trackEvent.At)
	assertDate("owner completed goal", byOrigin[[2]string{owner.ID, completed.ID}], completedEvent.At)
	detail, err = s.Goal(ctx, owner.ID, shared)
	sqltest.Require(t, err)
	assertDate("point lookup", detail, latest)
}
