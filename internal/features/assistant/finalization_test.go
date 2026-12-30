package assistant

import (
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"errors"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestBudgetSummaryUsesEvidenceWithoutToolsAndResumesOnce(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Tools    []json.RawMessage
			Messages []struct{ Content string }
		}
		if err := decodeModelFixture(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Tools) != 0 || len(body.Messages) != 3 ||
			!strings.Contains(body.Messages[0].Content, strings.TrimSpace(promptdata.Block("session/budget-summary"))) ||
			!strings.Contains(body.Messages[1].Content, "VERIFIED-SOURCE") || body.Messages[2].Content != "当前用户消息（只回答这一条）\nnews" {
			t.Errorf("summary lost constraints or evidence: %+v", body)
		}
		packageIndependentReply(w, nil)
	}))
	defer server.Close()
	store := &delegationPublicationStore{finishErr: errors.New("finish interrupted")}
	cp := runFixture{Version: 1,
		System:   "system",
		Rounds:   8,
		Messages: []runagent.Item{runagent.Text("user", "news"), runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "c", Name: "browser.open"}, Step: 8}}...), runagent.ToolResult("c", 8, "", "VERIFIED-SOURCE")},
	}
	raw, _ := json.Marshal(cp)
	work := workdata.Work{Submission: workdata.Submission{ID: "budget", SessionID: "s", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(raw)}}
	runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "test"}, nil, nil, nil, nil)
	if err := runtime.execute(t.Context(), work); err == nil {
		t.Fatal("missing finish interruption")
	}
	if calls != 1 || !store.last.SummaryDone || store.last.Final != "finished" || len(store.events) != 0 {
		t.Fatalf("summary not durable/private: %+v", store.last)
	}
	work.Resume, _ = fixtureValue(store.last)
	store.finishErr = nil
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || store.result != "finished" {
		t.Fatal("summary reran on restore")
	}
}

type interruptedPublicationStore struct {
	delegationPublicationStore
	stop bool
}

func (s *interruptedPublicationStore) recordTrace(ctx context.Context, w workdata.Work, raw runFixture) error {
	if err := s.workStore.recordTrace(ctx, w, raw); err != nil {
		return err
	}
	if s.stop && s.last.Repairs == 1 && !s.last.Active {
		s.stop = false
		return errors.New("interrupted after invalid decision checkpoint")
	}
	return nil
}
func TestPublicationRepairResumesWithoutLeakingInvalidOutput(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Tools    []json.RawMessage
			Messages []struct{ Content string }
		}
		_ = decodeModelFixture(r.Body, &body)
		if len(body.Tools) > 0 {
			t.Fatal("repair has tools")
		}
		if calls == 2 && !strings.Contains(body.Messages[0].Content, "唯一一次格式修正机会") {
			t.Fatal("missing repair instruction")
		}
		content := "PRIVATE-MALFORMED-OUTPUT"
		if calls == 2 {
			content = `{"action":"send","text":"本次未能完成核对。"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}}})
	}))
	defer server.Close()
	store := &interruptedPublicationStore{delegationPublicationStore: delegationPublicationStore{parentText: "news"}, stop: true}
	work := workdata.Work{Submission: workdata.Submission{ID: "continuation", SessionID: "fork", ParentID: "parent", Kind: "chat", DelegationContinuation: true}}
	runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "test"}, nil, nil, nil, nil)
	if err := runtime.execute(t.Context(), work); err == nil {
		t.Fatal("missing interruption")
	}
	if calls != 1 || store.last.DelegationDecision != "pending" {
		t.Fatal("invalid decision settled early")
	}
	// One bounded repair retains the candidate privately across restart. It
	// must not enter conversation history, visible output or a final answer.
	history, _ := json.Marshal(publicationHistory(store.last))
	if store.last.Messages[len(store.last.Messages)-1].Text() != "PRIVATE-MALFORMED-OUTPUT" || strings.Contains(string(history), "PRIVATE-MALFORMED") || store.last.Final != "" || len(store.events) != 0 {
		t.Fatal("invalid answer escaped private repair state")
	}
	raw, _ := json.Marshal(store.last)
	work.Resume = fixtureResume(raw)
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || store.result != "本次未能完成核对。" || store.failure != "" || len(store.events) != 0 {
		t.Fatalf("repair failed: calls=%d result=%s error=%s", calls, store.result, store.failure)
	}
}
