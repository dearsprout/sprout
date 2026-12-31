package ideas_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestIdeaCreatesReadableApp(t *testing.T) {
	s, owner, id, _ := sqltest.CompletionIdeaFixture(t, "markdown")
	ctx := t.Context()
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "Other conversation"})
	sqltest.Require(t, err)
	instance := httptest.NewServer(server.New(s, server.Config{}))
	t.Cleanup(instance.Close)
	card := "/api/v1/ideas/" + id
	call := func(method, path, payload string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, instance.URL+path, strings.NewReader(payload))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := instance.Client().Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, body, err
	}
	check := func(method, path, payload string, want int, dest any) []byte {
		t.Helper()
		code, body, err := call(method, path, payload)
		sqltest.Require(t, err)
		if code != want {
			t.Fatalf("%s %s returned HTTP %d, want %d: %s", method, path, code, want, body)
		}
		if dest != nil {
			sqltest.Require(t, json.Unmarshal(body, dest))
		}
		return body
	}
	var listed []ideasdata.Summary
	check("GET", "/api/v1/ideas", "", http.StatusOK, &listed)
	var detail ideasdata.Detail
	check("GET", card, "", http.StatusOK, &detail)
	if len(listed) != 2 || !slices.Contains(listed, detail.Summary) || len(detail.Items) != 2 || detail.Preview.Title == "" {
		t.Fatalf("catalogue preview returned %+v and %+v", listed, detail)
	}
	check("GET", "/api/v1/ideas/no-such-card", "", http.StatusNotFound, nil)
	requestID := recorderr.NewID()
	payload := fmt.Sprintf(`{"sessionId":%q,"requestId":%q,"mode":"selectedItems","itemIds":["compare","checklist"]}`, owner, requestID)
	origin := "/api/v1/sessions/" + owner
	var before []chatdata.Session
	check("GET", "/api/v1/sessions?kind=app", "", http.StatusOK, &before)
	for _, invalid := range []string{"[]", `["fictional"]`, `["compare","compare"]`} {
		bad := fmt.Sprintf(`{"sessionId":%q,"requestId":%q,"mode":"selectedItems","itemIds":%s}`, owner, requestID, invalid)
		check("POST", card+"/execute", bad, http.StatusBadRequest, nil)
	}
	check("POST", card+"/execute", fmt.Sprintf(`{"sessionId":"missing","requestId":%q}`, requestID), http.StatusNotFound, nil)
	// Fail late in the transaction after writing the proposed app, file,
	// and both messages. None of those writes should become visible.
	_, err = s.Pool.ExecContext(ctx, "CREATE TRIGGER test_idea_rollback BEFORE INSERT ON idea_executions BEGIN SELECT RAISE(ABORT,'controlled late write failure'); END")
	sqltest.Require(t, err)
	code, rollbackBody, attemptErr := call("POST", card+"/execute", payload)
	_, dropErr := s.Pool.ExecContext(ctx, "DROP TRIGGER test_idea_rollback")
	sqltest.Require(t, dropErr)
	sqltest.Require(t, attemptErr)
	if code != http.StatusInternalServerError {
		t.Fatalf("late execution failure returned %d: %s", code, rollbackBody)
	}
	var messages []chatdata.Message
	check("GET", origin+"/messages", "", http.StatusOK, &messages)
	var after []chatdata.Session
	check("GET", "/api/v1/sessions?kind=app", "", http.StatusOK, &after)
	if len(messages) != 0 || len(before) != len(after) {
		t.Fatalf("late failure leaked apps or messages: %+v, %+v", after, messages)
	}

	type result struct {
		Code int
		Body []byte
		Err  error
	}
	results := make(chan result, 3)
	start := make(chan struct{})
	for range cap(results) {
		go func() {
			<-start
			code, body, err := call("POST", card+"/execute", payload)
			results <- result{code, body, err}
		}()
	}
	close(start)
	var execution ideasdata.Execution
	var first []byte
	for range cap(results) {
		got := <-results
		sqltest.Require(t, got.Err)
		if got.Code != http.StatusCreated {
			t.Fatalf("concurrent retry returned %d: %s", got.Code, got.Body)
		}
		if first == nil {
			first = got.Body
			sqltest.Require(t, json.Unmarshal(first, &execution))
		} else if !bytes.Equal(got.Body, first) {
			t.Fatalf("execution changed on retry: %s vs %s", first, got.Body)
		}
	}
	if execution.Status != ideasdata.Completed || execution.SessionID != owner || execution.App.ID == "" ||
		execution.App.Kind != chatdata.SessionApp || execution.UserMessageID == "" || execution.AssistantMessageID == "" {
		t.Fatalf("incomplete execution receipt: %+v", execution)
	}
	check("POST", card+"/execute", fmt.Sprintf(`{"sessionId":%q,"requestId":%q}`, owner, requestID), http.StatusConflict, nil)
	check("POST", card+"/execute", fmt.Sprintf(`{"sessionId":%q,"requestId":%q}`, owner, recorderr.NewID()), http.StatusConflict, nil)
	check("POST", card+"/execute", fmt.Sprintf(`{"sessionId":%q,"requestId":%q}`, other.ID, requestID), http.StatusConflict, nil)
	reordered := fmt.Sprintf(`{"sessionId":%q,"requestId":%q,"mode":"selectedItems","itemIds":["checklist","compare"]}`, owner, requestID)
	if body := check("POST", card+"/execute", reordered, http.StatusCreated, nil); !bytes.Equal(body, first) {
		t.Fatalf("selection set order changed execution: %s", body)
	}
	check("GET", "/api/v1/sessions?kind=app", "", http.StatusOK, &after)
	if len(after) != len(before)+1 || !slices.ContainsFunc(after, func(app chatdata.Session) bool { return app.ID == execution.App.ID }) {
		t.Fatalf("created app is absent from the existing list: %+v", after)
	}
	app := "/api/v1/sessions/" + execution.App.ID
	var artifacts []artifactsdata.Artifact
	check("GET", app+"/artifacts", "", http.StatusOK, &artifacts)
	if len(artifacts) != 1 || artifacts[0].Path != "灵感成果.md" || artifacts[0].MediaType != "text/markdown" {
		t.Fatalf("app artifacts = %+v", artifacts)
	}
	file := check("GET", app+"/files?path="+url.QueryEscape(artifacts[0].Path), "", http.StatusOK, nil)
	if !bytes.Contains(file, []byte("公园")) || !bytes.Contains(file, []byte("查看天气")) {
		t.Fatalf("App contains the wrong selection: %s", file)
	}
	if content := check("GET", app+"/artifacts/"+artifacts[0].ID+"/content", "", http.StatusOK, nil); !bytes.Equal(file, content) {
		t.Fatalf("indexed artifact differs from workspace content: %s", content)
	}
	check("GET", origin+"/files?path="+url.QueryEscape(artifacts[0].Path), "", http.StatusNotFound, nil)
	check("GET", origin+"/messages", "", http.StatusOK, &messages)
	if len(messages) != 3 || messages[0].ID != execution.UserMessageID || messages[0].Text != "立即开始！" ||
		messages[0].Role != "user" || len(messages[0].Cards) != 1 || messages[0].Cards[0].ID != detail.ID ||
		messages[2].ID != execution.AssistantMessageID || messages[2].Text == "" || len(messages[2].Cards) != 0 || !messages[2].DeliveryPart || !messages[1].DeliveryPart || messages[1].Text != "" || messages[1].ID == messages[2].ID || messages[1].Role != "assistant" ||
		len(messages[1].Cards) != 1 || messages[1].Cards[0].ID != execution.App.ID {
		t.Fatalf("history did not preserve the linked activation: %+v", messages)
	}
	verifyIdeaReplay(t, ctx, instance, origin, execution)
	_, err = s.Pool.ExecContext(ctx, "UPDATE session_settings SET title='Updated app title' WHERE session_id=?1", execution.App.ID)
	sqltest.Require(t, err)
	if body := check("POST", card+"/execute", payload, http.StatusCreated, nil); !bytes.Equal(body, first) {
		t.Fatalf("later edits changed the execution receipt: %s vs %s", first, body)
	}
}

func verifyIdeaReplay(t *testing.T, ctx context.Context, instance *httptest.Server, path string, execution ideasdata.Execution) {
	t.Helper()
	streamCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(streamCtx, "GET", instance.URL+path+"/events?afterSeq=0", nil)
	sqltest.Require(t, err)
	response, err := instance.Client().Do(req)
	sqltest.Require(t, err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SSE status %d", response.StatusCode)
	}
	var user, assistant, answer bool
	scan := bufio.NewScanner(response.Body)
	for scan.Scan() {
		line, ok := bytes.CutPrefix(scan.Bytes(), []byte("data: "))
		if !ok {
			continue
		}
		var event chatdata.Event
		sqltest.Require(t, json.Unmarshal(line, &event))
		if event.Type == "message.created" {
			var data struct {
				Cards []chatdata.Card
			}
			sqltest.Require(t, json.Unmarshal(event.Data, &data))
			answer = answer || sqltest.EventMessage(t, event).ID == execution.AssistantMessageID
			if len(data.Cards) == 1 {
				user = user || sqltest.EventMessage(t, event).ID == execution.UserMessageID && data.Cards[0].ID == execution.IdeaID
				assistant = assistant || sqltest.EventMessage(t, event).ID != execution.AssistantMessageID && data.Cards[0].ID == execution.App.ID
			}
		}
		if event.Type == "idea.updated" && bytes.Contains(event.Data, []byte(`"state":"completed"`)) {
			var saved ideasdata.Execution
			sqltest.Require(t, json.Unmarshal(event.Data, &saved))
			if !user || !assistant || !answer || saved.ID != execution.ID || saved.App.ID != execution.App.ID {
				t.Fatalf("execution event does not follow the linked messages: %+v", saved)
			}
			return
		}
	}
	t.Fatalf("missing execution event on replay: %v", scan.Err())
}
