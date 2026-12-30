package chat_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestQuickReplies(t *testing.T) {
	s, ctx := sqltest.Database(t)
	const initial = "I want to practice reading short stories for four weeks."
	const assistant = "Which two days would suit your Short Story Practice?"
	const finished = "I'll use those days for your reading goal."
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role       string
				Content    string
				ToolCallID string `json:"tool_call_id"`
			}
			Tools []struct {
				Function llm.Tool
			}
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) == 0 {
			http.Error(w, "invalid inference request", http.StatusBadRequest)
			return
		}
		var toolVisible bool
		for _, tool := range input.Tools {
			if tool.Function.Name == chatdata.OfferQuickReplies {
				toolVisible = true
			}
		}
		last := input.Messages[len(input.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		if !toolVisible {
			if last.Role != "user" {
				t.Error("namespace schema was not retained after loading")
				http.Error(w, "missing schema", 500)
				return
			}
			var names []string
			for _, tool := range input.Tools {
				names = append(names, tool.Function.Name)
			}
			sqltest.WriteNamespaceLoad(t, w, names, "load-chat", "chat")
			return
		}
		if last.ToolCallID == "load-chat" {
			if got := discovery.LoadedToolNamespaces(last.Content); len(got) != 1 || got[0] != "chat" {
				t.Errorf("invalid namespace receipt: %s", last.Content)
			}
			for i := len(input.Messages) - 2; i >= 0; i-- {
				if input.Messages[i].Role == "user" {
					last = input.Messages[i]
					break
				}
			}
		}
		switch {
		case last.Role == "tool" && last.ToolCallID == "offer-1":
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, assistant)
		case last.Role == "user" && last.Content == initial:
			sqltest.WriteToolCall(w, "offer-1", chatdata.OfferQuickReplies, `{"options":["Monday and Thursday","Tuesday and Friday"]}`)
		default:
			if last.Role != "user" || last.Content != "Monday and Thursday" && last.Content != "Tuesday and Friday" {
				t.Errorf("unexpected model continuation: %+v", last)
			}
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, finished)
		}

	}))
	t.Cleanup(fixture.Close)
	runner := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture", Models: []string{"other"}}, nil, nil, nil, nil)
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = runner.Run(runCtx)
	}()
	t.Cleanup(func() { cancel(); <-stopped })

	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Short Story Practice"})
	sqltest.Require(t, err)
	foreign, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Another conversation"})
	sqltest.Require(t, err)
	instance := httptest.NewServer(server.New(s, server.Config{Models: []string{"fixture", "other"}}))
	t.Cleanup(instance.Close)
	path := "/api/v1/sessions/" + session.ID
	qrCall := func(method, url, body string, out any) (int, error) {
		req, err := http.NewRequestWithContext(ctx, method, instance.URL+url, strings.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := instance.Client().Do(req)
		if err != nil {
			return 0, err
		}
		defer response.Body.Close()
		if out == nil || response.StatusCode >= 400 {
			_, err = io.Copy(io.Discard, response.Body)
		} else {
			err = json.NewDecoder(response.Body).Decode(out)
		}
		return response.StatusCode, err
	}
	checkCall := func(method, url, body string, expected int, out any) {
		t.Helper()
		code, err := qrCall(method, url, body, out)
		sqltest.Require(t, err)
		if code != expected {
			t.Fatalf("%s %s: got HTTP %d, want %d", method, url, code, expected)
		}
	}
	var start workdata.Work
	checkCall("POST", path+"/messages", fmt.Sprintf(`{"text":%q,"goalCategory":"interests"}`, initial), http.StatusAccepted, &start)
	waitForQuickReplyWork(t, s, ctx, session.ID, start.ID)
	var messages []chatdata.Message
	checkCall("GET", path+"/messages", "", http.StatusOK, &messages)
	if len(messages) != 2 || messages[1].Text != assistant || messages[1].QuickReplies == nil {
		t.Fatalf("published offer missing from history: %+v", messages)
	}
	host, offer := messages[1], messages[1].QuickReplies
	if len(offer.Options) != 2 || offer.Options[0].ID == offer.Options[1].ID || offer.SelectedID != "" {
		t.Fatalf("initial offer = %+v", offer)
	}
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: session.ID})
	sqltest.Require(t, err)
	messages = nil
	checkCall("GET", "/api/v1/sessions/"+fork.ID+"/messages", "", http.StatusOK, &messages)
	if len(messages) != 2 || messages[1].ID != host.ID || messages[1].QuickReplies != nil {
		t.Fatalf("fork contains an actionable inherited offer: %+v", messages)
	}
	choicePath := path + "/messages/" + host.ID + "/quick-replies"
	firstBody := fmt.Sprintf(`{"choiceId":%q,"text":"replace the reply"}`, offer.Options[0].ID)
	checkCall("POST", choicePath, `{"choiceId":"\u0000"}`, http.StatusBadRequest, nil)
	checkCall("POST", choicePath, `{"choiceId":"outside-offer"}`, http.StatusNotFound, nil)
	for _, wrongID := range []string{foreign.ID, fork.ID} {
		checkCall("POST", "/api/v1/sessions/"+wrongID+"/messages/"+host.ID+"/quick-replies", firstBody, http.StatusNotFound, nil)
	}
	checkCall("POST", path+"/messages/"+messages[0].ID+"/quick-replies", firstBody, http.StatusNotFound, nil)

	// A failure while writing the selection event must roll back the work,
	// the user message, and the selected option together.
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER test_quick_reply_rollback BEFORE INSERT ON chat_events WHEN NEW.event_name='message.updated' BEGIN SELECT RAISE(ABORT,'controlled quick reply failure'); END`)
	sqltest.Require(t, err)
	code, selectionErr := qrCall("POST", choicePath, firstBody, nil)
	_, dropErr := s.Pool.ExecContext(ctx, `DROP TRIGGER test_quick_reply_rollback`)
	sqltest.Require(t, dropErr)
	sqltest.Require(t, selectionErr)
	if code != http.StatusInternalServerError {
		t.Fatalf("failing selection event returned %d", code)
	}
	checkCall("GET", path+"/messages", "", http.StatusOK, &messages)
	if len(messages) != 2 || messages[1].QuickReplies.SelectedID != "" {
		t.Fatalf("selection changed history after rollback: %+v", messages)
	}
	workBefore, err := s.Work(ctx, session.ID)
	sqltest.Require(t, err)
	if len(workBefore) != 1 {
		t.Fatalf("failed selection enqueued work: %+v", workBefore)
	}

	type result struct {
		id   string
		code int
		work workdata.Work
		err  error
	}
	results := make(chan result, 4)
	begin := make(chan struct{})
	for _, option := range offer.Options {
		for range 2 {
			go func() {
				<-begin
				var work workdata.Work
				code, err := qrCall("POST", choicePath, fmt.Sprintf(`{"choiceId":%q}`, option.ID), &work)
				results <- result{option.ID, code, work, err}
			}()
		}
	}
	close(begin)
	var winner result
	var successes, conflicts int
	for range cap(results) {
		got := <-results
		sqltest.Require(t, got.err)
		switch got.code {
		case http.StatusAccepted:
			successes++
			if winner.work.ID != "" && (winner.work.ID != got.work.ID || winner.id != got.id) {
				t.Fatalf("same offer produced two jobs: %+v and %+v", winner, got)
			}
			winner = got
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent result: %+v", got)
		}
	}
	if successes != 2 || conflicts != 2 || winner.work.ID == "" {
		t.Fatalf("successes = %d, conflicts = %d", successes, conflicts)
	}
	waitForQuickReplyWork(t, s, ctx, session.ID, winner.work.ID)
	var retry workdata.Work
	checkCall("POST", choicePath, fmt.Sprintf(`{"choiceId":%q,"model":"other"}`, winner.id), http.StatusAccepted, &retry)
	if retry.ID != winner.work.ID || retry.Model != winner.work.Model {
		t.Fatalf("repeat selection changed work: %+v", retry)
	}
	checkCall("GET", path+"/messages", "", http.StatusOK, &messages)
	if len(messages) != 4 || messages[1].QuickReplies.SelectedID != winner.id ||
		messages[2].Role != "user" || messages[2].Text != winner.work.Text || messages[3].Text != finished {
		t.Fatalf("history after selection = %+v", messages)
	}
	readQuickReplyReplay(t, ctx, instance, path, host, messages[2], offer, winner.id)
	changes, err := s.Events(ctx, session.ID, host.Seq, 100)
	sqltest.Require(t, err)
	selections, replies := 0, 0
	for _, e := range changes {
		msg := sqltest.EventMessage(t, e)
		if e.Type == "message.updated" {
			if msg.ID != host.ID {
				t.Fatalf("unexpected changed message %s", msg.ID)
			}
			selections++
		}
		if e.Type == "message.created" && msg.Role == "user" {
			replies++
		}
	}
	if selections != 1 || replies != 1 {
		t.Fatalf("selection changes %d, user replies %d", selections, replies)
	}
}

func TestQuickRepliesResumeFromSavedFinal(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Recover short story options"})
	sqltest.Require(t, err)
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Suggest two days"})
	sqltest.Require(t, err)
	old, err := s.Claim(ctx, "interrupted-model", time.Minute)
	sqltest.Require(t, err)
	if old.ID != work.ID {
		t.Fatalf("claimed %q, want %q", old.ID, work.ID)
	}
	options := []chatdata.QuickReplyOption{
		{ID: recorderr.NewID(), Text: "Monday"},
		{ID: recorderr.NewID(), Text: "Friday"},
	}
	const final = "Which day do you prefer?"
	checkpoint, err := json.Marshal(sqltest.RunFixture{Version: 1,
		System:   "fixture",
		Final:    final,
		Messages: []runagent.Item{runagent.Text("user", work.Text)},

		QuickReplies: options,
	})
	sqltest.Require(t, err)
	sqltest.PinPrompts(t, s, old)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, old, checkpoint))
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].QuickReplies != nil {
		t.Fatalf("options visible before finish: %+v", messages)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	if err := s.FinishWithQuickReplies(ctx, old, final, options); !errors.Is(err, job.ErrLease) {
		t.Fatalf("expired worker was not refused: %v", err)
	}
	runner := sqltest.NewRuntime(s, inference.Config{}, nil, nil, nil, nil)
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = runner.Run(runCtx)
	}()
	t.Cleanup(func() { cancel(); <-stopped })
	waitForQuickReplyWork(t, s, ctx, session.ID, work.ID)
	messages, err = s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[1].Text != final || messages[1].QuickReplies == nil ||
		len(messages[1].QuickReplies.Options) != len(options) ||
		messages[1].QuickReplies.Options[0] != options[0] || messages[1].QuickReplies.Options[1] != options[1] {
		t.Fatalf("restored reply changed saved options: %+v", messages)
	}
}

func waitForQuickReplyWork(t *testing.T, s *sqlite.Store, ctx context.Context, sessionID, id string) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		work, err := s.WorkByID(ctx, sessionID, id)
		sqltest.Require(t, err)
		switch work.State {
		case "completed":
			return
		case "failed", "cancelled":
			t.Fatalf("fixture work ended with %s: %s", work.State, work.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("fixture work did not complete")
}

func readQuickReplyReplay(t *testing.T, ctx context.Context, instance *httptest.Server, path string, host, user chatdata.Message, original *chatdata.QuickReplies, selected string) {
	t.Helper()
	streamCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(streamCtx, "GET", instance.URL+path+"/events", nil)
	sqltest.Require(t, err)
	req.Header.Set("Last-Event-ID", strconv.FormatInt(host.Seq-1, 10))
	resp, err := instance.Client().Do(req)
	sqltest.Require(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream HTTP %d", resp.StatusCode)
	}
	var seenOffer, seenUser, seenSelection bool
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		raw, ok := bytes.CutPrefix(scanner.Bytes(), []byte("data: "))
		if !ok {
			continue
		}
		var event chatdata.Event
		sqltest.Require(t, json.Unmarshal(raw, &event))
		msg := sqltest.EventMessage(t, event)
		switch {
		case msg.ID == host.ID && event.Type == "message.created":
			seenOffer = msg.Role == "assistant" && msg.QuickReplies != nil && len(msg.QuickReplies.Options) == 2 &&
				msg.QuickReplies.Options[0] == original.Options[0] && msg.QuickReplies.Options[1] == original.Options[1]
		case msg.ID == user.ID:
			seenUser = event.Type == "message.created" && msg.Role == "user" && msg.Text == user.Text
		case event.Type == "message.updated":
			seenSelection = msg.ID == host.ID && msg.QuickReplies != nil && msg.QuickReplies.SelectedID == selected
		}
		if seenOffer && seenUser && seenSelection {
			break
		}
	}
	if !seenOffer || !seenUser || !seenSelection {
		t.Fatalf("missing replay frames: offer=%v user=%v selection=%v err=%v", seenOffer, seenUser, seenSelection, scanner.Err())
	}
}
