package work_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestModelAdmissionReplayHTTP(t *testing.T) {
	s, ctx := sqltest.Database(t)
	const oldModel, newModel = "admission-old", "admission-new"
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Model replay"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Foreign replay session"})
	sqltest.Require(t, err)
	path := "/api/v1/sessions/" + session.ID
	otherPath := "/api/v1/sessions/" + other.ID

	cancelWork := func(id string) {
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sqltest.Require(t, s.CancelWork(cleanup, id))
		})
	}
	publishOffer := func() (messageID, firstChoice, otherChoice string) {
		t.Helper()
		host, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Prepare choice fixture"})
		sqltest.Require(t, err)
		cancelWork(host.ID)
		options := []chatdata.QuickReplyOption{
			{ID: recorderr.NewID(), Text: "First choice"},
			{ID: recorderr.NewID(), Text: "Second choice"},
		}
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.FinishMessage(ctx, tx, host, "Pick one option.", options)
		}))
		messages, err := s.Messages(ctx, session.ID, 10)
		sqltest.Require(t, err)
		last := messages[len(messages)-1]
		if last.QuickReplies == nil || len(last.QuickReplies.Options) != 2 || last.QuickReplies.Options[0] != options[0] {
			t.Fatalf("no actionable offer in fixture message: %+v", last)
		}
		return last.ID, options[0].ID, options[1].ID
	}
	chosenMessage, chosenOption, alternative := publishOffer()
	freshMessage, freshOption, _ := publishOffer()

	type request struct {
		path string
		body map[string]string
	}
	chat := func(id, sessionPath string) request {
		return request{sessionPath + "/messages", map[string]string{"id": id, "text": "Read the old work"}}
	}
	feed := func(id, sessionID string) request {
		return request{"/api/v1/feed/runs", map[string]string{"id": id, "sessionId": sessionID, "instruction": "Draft the original run"}}
	}
	firstMessage := func(id, requestID string) request {
		return request{"/api/v1/sessions/" + id + "/first-message", map[string]string{"requestId": requestID, "text": "Start the original side chat"}}
	}
	choose := func(sessionPath, messageID, optionID string) request {
		return request{sessionPath + "/messages/" + messageID + "/quick-replies", map[string]string{"choiceId": optionID}}
	}
	app := func(models ...string) http.Handler {
		return server.New(s, server.Config{Models: models})
	}
	post := func(t *testing.T, handler http.Handler, input request, model string, want int) workdata.Work {
		t.Helper()
		body := maps.Clone(input.body)
		if model != "" {
			body["model"] = model
		}
		data, err := json.Marshal(body)
		sqltest.Require(t, err)
		req := httptest.NewRequest(http.MethodPost, "http://localhost"+input.path, bytes.NewReader(data)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("POST %s with model %q returned HTTP %d, want %d: %s", input.path, model, response.Code, want, response.Body)
		}
		if want != http.StatusAccepted {
			return workdata.Work{}
		}
		var result struct {
			workdata.Work
			First *workdata.Work `json:"work"`
		}
		sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &result))
		if result.First != nil {
			return *result.First
		}
		if input.path == "/api/v1/feed/runs" {
			work, err := s.WorkByID(ctx, input.body["sessionId"], result.ID)
			sqltest.Require(t, err)
			return work
		}
		return result.Work
	}

	chatID, feedID, draftID, requestID := recorderr.NewID(), recorderr.NewID(), recorderr.NewID(), recorderr.NewID()
	tests := []struct {
		name, initialModel string
		accepted, fresh    request
		foreign            request
		foreignStatus      int
		changeKey          string
		changeValue        string
		work               workdata.Work
	}{
		{name: "chat", accepted: chat(chatID, path), fresh: chat(recorderr.NewID(), path),
			foreign: chat(chatID, otherPath), foreignStatus: http.StatusConflict, changeKey: "text", changeValue: "Different chat"},
		{name: "feed", initialModel: oldModel, accepted: feed(feedID, session.ID), fresh: feed(recorderr.NewID(), session.ID),
			foreign: feed(feedID, other.ID), foreignStatus: http.StatusConflict, changeKey: "instruction", changeValue: "Different post"},
		{name: "quick_reply", initialModel: oldModel, accepted: choose(path, chosenMessage, chosenOption), fresh: choose(path, freshMessage, freshOption),
			foreign: choose(otherPath, chosenMessage, chosenOption), foreignStatus: http.StatusNotFound, changeKey: "choiceId", changeValue: alternative},
		{name: "first_message", accepted: firstMessage(draftID, requestID), fresh: firstMessage(recorderr.NewID(), recorderr.NewID()),
			foreign: firstMessage(recorderr.NewID(), requestID), foreignStatus: http.StatusConflict, changeKey: "text", changeValue: "Different draft"},
	}
	initial := app(oldModel, newModel)
	for i := range tests {
		fixture := &tests[i]
		fixture.work = post(t, initial, fixture.accepted, fixture.initialModel, http.StatusAccepted)
		if fixture.work.ID == "" || fixture.work.Model != oldModel {
			t.Fatalf("%s accepted work = %+v", fixture.name, fixture.work)
		}
		cancelWork(fixture.work.ID)
	}
	var countBefore, sessionsBefore int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items").Scan(&countBefore))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&sessionsBefore))
	assertReplay := func(t *testing.T, handler http.Handler, input request, original workdata.Work, model string) {
		t.Helper()
		work := post(t, handler, input, model, http.StatusAccepted)
		if work.ID != original.ID || work.Model != original.Model || work.SessionID != original.SessionID {
			t.Fatalf("replay changed work identity or model: got %+v, want %+v", work, original)
		}
	}

	replaced := app(newModel)
	disabled := app()
	for _, fixture := range tests {
		t.Run(fixture.name, func(t *testing.T) {
			for _, handler := range []http.Handler{replaced, disabled} {
				assertReplay(t, handler, fixture.accepted, fixture.work, "")
				assertReplay(t, handler, fixture.accepted, fixture.work, oldModel)
			}
			post(t, replaced, fixture.fresh, oldModel, http.StatusBadRequest)
			post(t, disabled, fixture.fresh, "", http.StatusServiceUnavailable)
			post(t, disabled, fixture.fresh, oldModel, http.StatusServiceUnavailable)

			changed := request{fixture.accepted.path, maps.Clone(fixture.accepted.body)}
			changed.body[fixture.changeKey] = fixture.changeValue
			post(t, replaced, changed, newModel, http.StatusConflict)
			post(t, replaced, fixture.foreign, newModel, fixture.foreignStatus)
			post(t, replaced, fixture.foreign, "other-model", fixture.foreignStatus)
			if fixture.name == "quick_reply" {
				assertReplay(t, replaced, fixture.accepted, fixture.work, newModel)
			} else {
				post(t, replaced, fixture.accepted, newModel, http.StatusConflict)
			}
		})
	}

	var countAfter, sessionsAfter int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items").Scan(&countAfter))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&sessionsAfter))
	if countAfter != countBefore || sessionsAfter != sessionsBefore {
		t.Fatalf("replays or rejected admissions wrote records: work %d → %d, sessions %d → %d",
			countBefore, countAfter, sessionsBefore, sessionsAfter)
	}
}
