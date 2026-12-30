package goals_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestGoalTreeActions(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	request := func(method, path, body string, expected int, into any) {
		t.Helper()
		response := sqltest.ReadingRequest(ctx, api, method, path, body)
		if response.Code != expected {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.Code, expected, response.Body)
		}
		if into != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), into))
		}
	}
	var capabilities map[string]bool
	request(http.MethodGet, "/api/v1/sessions/capabilities", "", http.StatusOK, &capabilities)
	if !capabilities["goalTreeActions"] || !capabilities["goalDiscussionReferences"] {
		t.Fatalf("missing goal capabilities: %v", capabilities)
	}
	createSession := func(name string) chatdata.Session {
		t.Helper()
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: name})
		sqltest.Require(t, err)
		return session
	}
	owner, other := createSession("子目标来源"), createSession("同 ID 的旁聊")
	base := "/api/v1/sessions/" + owner.ID + "/goals"
	parentID, alternativeID, childID, remainingID := recorderr.NewID(), recorderr.NewID(), recorderr.NewID(), recorderr.NewID()
	create := func(sessionID, id string) goalsdata.Goal {
		t.Helper()
		item, err := s.CreateGoal(ctx, sessionID, goalsdata.Creation{ID: id, Body: "父目标"})
		sqltest.Require(t, err)
		return item
	}
	parent := create(owner.ID, parentID)
	create(owner.ID, alternativeID)
	otherParent := create(other.ID, parentID)
	otherOnly := create(other.ID, recorderr.NewID())
	tracking, err := s.CreateTrackingGoal(ctx, owner.ID, goalsdata.Creation{Body: "追踪根项"}, "tree-tracking")
	sqltest.Require(t, err)
	withParent := func(id, parent, text string) string {
		return fmt.Sprintf(`{"id":%q,"parentGoalId":%q,"body":%q}`, id, parent, text)
	}
	revision := func(id string) int64 {
		t.Helper()
		item, err := s.Goal(ctx, owner.ID, id)
		sqltest.Require(t, err)
		return item.Revision
	}
	snapshot := func() goalsdata.OwnerSnapshot {
		t.Helper()
		item, err := s.OwnerGoalSnapshot(ctx)
		sqltest.Require(t, err)
		return item
	}
	var child, repeat goalsdata.Goal
	childPayload := withParent(childID, parentID, "第一项")
	request(http.MethodPost, base, childPayload, http.StatusCreated, &child)
	if child.ParentGoalID != parentID || child.Revision != 1 || child.LastEventAt == nil || revision(parentID) != parent.Revision+1 {
		t.Fatalf("child or parent missing from the atomic mutation: child=%+v", child)
	}
	start := snapshot().Revision
	request(http.MethodPost, base, childPayload, http.StatusCreated, &repeat)
	if !reflect.DeepEqual(repeat, child) {
		t.Fatalf("same create did not replay the child: %+v", repeat)
	}
	request(http.MethodPost, base, withParent(childID, alternativeID, "第一项"), http.StatusConflict, nil)
	request(http.MethodPost, base, withParent(recorderr.NewID(), child.ID, "无效下一级"), http.StatusConflict, nil)
	request(http.MethodPost, base, withParent(recorderr.NewID(), tracking.ID, "跨来源"), http.StatusConflict, nil)
	request(http.MethodPost, base, withParent(recorderr.NewID(), otherOnly.ID, "跨会话"), http.StatusNotFound, nil)
	request(http.MethodPost, base, withParent(childID, childID, "自父"), http.StatusBadRequest, nil)
	request(http.MethodDelete, base+"/"+parentID, "", http.StatusBadRequest, nil)
	request(http.MethodDelete, base+"/"+parentID+"?revision=1&revision=2", "", http.StatusBadRequest, nil)
	request(http.MethodDelete, base+"/"+parentID+"?revision=1", "", http.StatusConflict, nil)
	request(http.MethodDelete, "/api/v1/sessions/"+other.ID+"/goals/"+childID+"?revision=1", "", http.StatusNotFound, nil)
	if snapshot().Revision != start || revision(parentID) != parent.Revision+1 {
		t.Fatal("conflicts or replay advanced the parent or event log")
	}
	var scoped goalsdata.Snapshot
	request(http.MethodGet, base+"/snapshot", "", http.StatusOK, &scoped)
	found := false
	for _, item := range scoped.Goals {
		if item.ID == childID {
			found = item.ParentGoalID == parentID
		}
	}
	if !found {
		t.Fatalf("scope did not publish child identity: %+v", scoped)
	}
	entries, err := s.GoalEntries(ctx, owner.ID, childID, nil)
	sqltest.Require(t, err)
	if len(entries) != 1 || entries[0].Kind != goalsdata.Created {
		t.Fatalf("child initial activity missing: %+v", entries)
	}

	discussion := workdata.Submission{ID: recorderr.NewID(), SessionID: other.ID, Text: "保留这张目标卡",
		GoalReference: workdata.GoalReference{SessionID: owner.ID, GoalID: childID}}
	accepted, err := s.Submit(ctx, discussion)
	sqltest.Require(t, err)
	request(http.MethodPatch, base+"/"+childID, `{"revision":1,"title":"改显示名称"}`, http.StatusOK, &child)
	if child.ParentGoalID != parentID || child.Title != "改显示名称" || child.Revision != 2 {
		t.Fatalf("rename changed child identity: %+v", child)
	}
	childURL := base + "/" + childID + "?revision=2"
	start = snapshot().Revision
	request(http.MethodDelete, childURL, "", http.StatusNoContent, nil)
	request(http.MethodDelete, childURL, "", http.StatusNoContent, nil)
	request(http.MethodDelete, base+"/"+childID+"?revision=1", "", http.StatusConflict, nil)
	if revision(parentID) != parent.Revision+2 {
		t.Fatal("removing a child did not advance the surviving parent once")
	}
	events, err := s.OwnerGoalEvents(ctx, start)
	sqltest.Require(t, err)
	if len(events) != 2 || events[0].Change != "deleted" || events[0].GoalID != childID ||
		events[0].SessionID != owner.ID || events[1].Change != "updated" || events[1].GoalID != parentID {
		t.Fatalf("wrong replay of child deletion and parent revision: %+v", events)
	}
	sse := httptest.NewServer(api)
	t.Cleanup(sse.Close)
	replayEvent := openOwnerGoalSSE(t, sse, "0", fmt.Sprint(start))()
	if replayEvent.Seq != events[0].Seq || replayEvent.GoalID != childID ||
		replayEvent.SessionID != owner.ID || replayEvent.Change != "deleted" {
		t.Fatalf("Last-Event-ID replay did not deliver the deleted child: %+v", replayEvent)
	}
	request(http.MethodGet, base+"/"+childID+"/entries", "", http.StatusNotFound, nil)
	request(http.MethodPost, base, childPayload, http.StatusNotFound, nil)
	replayed, err := s.Submit(ctx, discussion)
	sqltest.Require(t, err)
	if replayed.ID != accepted.ID {
		t.Fatalf("deletion changed accepted chat identity: %+v", replayed)
	}
	discussion.ID = recorderr.NewID()
	if _, err := s.Submit(ctx, discussion); !errors.Is(err, chatdata.ErrGoalReferenceNotFound) {
		t.Fatalf("new discussion of a deleted goal = %v", err)
	}
	messages, err := s.Messages(ctx, other.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || len(messages[0].Cards) != 1 {
		t.Fatalf("discussion history changed after deleting the goal: %+v", messages)
	}
	ref := messages[0].Cards[0]
	if ref.Kind != "goal" || ref.SessionID != owner.ID || ref.ID != childID || ref.Title != "第一项" {
		t.Fatalf("historical card lost its original identity/title: %+v", ref)
	}

	request(http.MethodPost, base, withParent(remainingID, parentID, "整枝要删除的子级"), http.StatusCreated, nil)
	start = snapshot().Revision
	rootURL := fmt.Sprintf("%s/%s?revision=%d", base, parentID, revision(parentID))
	request(http.MethodDelete, rootURL, "", http.StatusNoContent, nil)
	events, err = s.OwnerGoalEvents(ctx, start)
	sqltest.Require(t, err)
	removed := map[string]bool{}
	for _, event := range events {
		if event.SessionID != owner.ID || event.Change != "deleted" {
			t.Fatalf("unrelated deletion event: %+v", event)
		}
		removed[event.GoalID] = true
	}
	if len(events) != 2 || !removed[remainingID] || !removed[parentID] {
		t.Fatalf("root did not delete the exact branch: %+v", events)
	}
	for _, id := range []string{remainingID, parentID} {
		request(http.MethodGet, base+"/"+id+"/entries", "", http.StatusNotFound, nil)
	}
	otherAfter, err := s.Goal(ctx, other.ID, parentID)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(otherAfter, otherParent) || revision(alternativeID) != 1 || revision(tracking.ID) != 1 {
		t.Fatal("deletion changed another scope or group")
	}
	sqltest.Require(t, s.DeleteSession(ctx, owner.ID))
}
