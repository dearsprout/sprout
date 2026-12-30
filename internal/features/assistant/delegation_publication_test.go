package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	"github.com/dearsprout/sprout/internal/features/identity"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type delegationPublicationStore struct {
	workStore
	parentText string
	finishErr  error
	finishes   int
}

func (s *delegationPublicationStore) WorkByID(_ context.Context, sessionID, parentID string) (workdata.Work, error) {
	if sessionID != "fork" || parentID != "parent" {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	return workdata.Work{Submission: workdata.Submission{Text: s.parentText}}, nil
}

func (*delegationPublicationStore) DelegatedResults(_ context.Context, work workdata.Work) ([]workdata.Work, error) {
	if work.SessionID != "fork" || work.ParentID != "parent" || !work.DelegationContinuation {
		return nil, recorderr.ErrNotFound
	}
	return []workdata.Work{{
		Submission: workdata.Submission{Text: "Check the publisher"}, Work: job.Work[workdata.Resume]{State: "completed",
			Result: "PRIVATE-REPORT"},
	}}, nil
}

func (s *delegationPublicationStore) Finish(ctx context.Context, work workdata.Work, text, failure string) error {
	if s.finishErr != nil {
		return s.finishErr
	}
	s.finishes++
	return s.workStore.Finish(ctx, work, text, failure)
}

func TestDelegationPublicationSettlesSavedDecisionWithoutStreamingOrRerun(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	for id, text := range map[persona.PersonaDocumentID]string{
		persona.IdentityDocument: "---\nname: 青芽\nprivate: PRIVATE字段\n---\n性格直爽\n<!--\n气质：PRIVATE注释\n-->",
		persona.SoulDocument:     "说话用短句<!-- PRIVATE注释 -->",
		persona.UserDocument:     "PRIVATE用户资料",
		persona.MemoryDocument:   "PRIVATE记忆",
		persona.AgentsDocument:   "PRIVATE约定",
	} {
		if _, err := docs.SavePersonaDocument(id, text, "missing"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, request, decision, text string
		status                        roles.Decision
	}{
		{"explicit promise", "Please tell me when the check is done.", `{"action":"send","text":"核对完成，来源已确认。"}`, "核对完成，来源已确认。", roles.DelegationSend},
		{"nothing to add", "This was already answered. No follow-up needed.", `{"action":"silent"}`, "", roles.DelegationSilent},
		{"invalid decision", "Please tell me when the check is done.", `{"action":"silent","text":"PRIVATE-REPORT"}`, "", roles.DelegationInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expectedRequests := int32(1)
			expectedPublic := tc.text
			if tc.status == roles.DelegationInvalid {
				expectedRequests = 2
				expectedPublic = promptdata.Block("delegation/publication-failure")
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var body struct {
					ToolChoice string `json:"tool_choice"`
					Stream     bool
					Tools      []json.RawMessage
					Messages   []struct{ Content string }
				}
				if err := decodeModelFixture(r.Body, &body); err != nil {
					t.Error(err)
					return
				}
				if body.ToolChoice != "none" || !body.Stream || len(body.Tools) != 0 || len(body.Messages) < 2 ||
					!strings.Contains(body.Messages[0].Content, `{"action":"silent"}`) ||
					!strings.Contains(body.Messages[len(body.Messages)-1].Content, tc.request) ||
					!strings.Contains(body.Messages[len(body.Messages)-1].Content, "PRIVATE-REPORT") {
					t.Errorf("unexpected private continuation request: %+v", body)
				}
				if len(body.Messages) > 0 {
					system := body.Messages[0].Content
					if !strings.Contains(system, `"name":"青芽"`) || !strings.Contains(system, "性格直爽") ||
						!strings.Contains(system, "说话用短句") || strings.Contains(system, "PRIVATE") {
						t.Error("publication or repair lost the assistant identity or included private data")
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				decision, err := json.Marshal(tc.decision)
				if err != nil {
					t.Error(err)
					return
				}
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", decision)
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()

			interruption := errors.New("interrupted before the finish transaction")
			store := &delegationPublicationStore{parentText: tc.request, finishErr: interruption}
			work := workdata.Work{Submission: workdata.Submission{
				ID: "continuation", SessionID: "fork", ParentID: "parent", Kind: "chat", DelegationContinuation: true,
			}}
			config := inference.Config{Endpoint: server.URL, Model: "fixture"}
			if err := newTestRuntime(store, config, nil, docs, nil, nil).execute(t.Context(), work); !errors.Is(err, interruption) {
				t.Fatalf("expected interruption after decision was saved, got %v", err)
			}
			if store.last.Final != tc.text || store.last.DelegationDecision != tc.status || store.last.Active ||
				requests.Load() != expectedRequests || len(store.events) != 0 || store.finishes != 0 {
				t.Fatalf("decision was not durable and private before finish: calls=%d events=%v checkpoint=%+v",
					requests.Load(), store.events, store.last)
			}

			history := publicationHistory(store.last)
			if len(history) < 2 || history[0].Role != "user" || history[0].Quoted || history[0].Text() != tc.request || !history[len(history)-1].Quoted {
				t.Fatalf("publication lost user/report provenance: %+v", history)
			}

			checkpoint, err := json.Marshal(store.last)
			if err != nil {
				t.Fatal(err)
			}
			wireDecision, err := json.Marshal(tc.decision)
			if err != nil {
				t.Fatal(err)
			}
			var saved struct{ System, Final string }
			if err := json.Unmarshal(checkpoint, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Final != tc.text || !strings.Contains(saved.System, delegationSynthesisInstructions(t.Context())+"\n<identity_profile>") || (tc.status != roles.DelegationInvalid && bytes.Contains([]byte(saved.Final), wireDecision)) {
				t.Fatal("checkpoint failed to preserve current private decision contract")
			}

			store.finishErr = nil
			work.Resume = fixtureResume(checkpoint)
			if err := newTestRuntime(store, config, nil, docs, nil, nil).execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if store.result != expectedPublic || (store.failure != "") != (tc.status == roles.DelegationInvalid) || store.finishes != 1 ||
				requests.Load() != expectedRequests || len(store.events) != 0 || strings.Contains(store.failure, "PRIVATE-REPORT") {
				t.Fatalf("unexpected recovery: result=%q failure=%q finishes=%d calls=%d events=%v",
					store.result, store.failure, store.finishes, requests.Load(), store.events)
			}
		})
	}
}

func TestDelegationPublicationRejectsUnboundCheckpoint(t *testing.T) {
	checkpoint, err := json.Marshal(runFixture{Version: 1, System: "old system", Final: "saved reply"})
	if err != nil {
		t.Fatal(err)
	}
	store := &snapshotStore{}
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", DelegationContinuation: true}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(checkpoint)}}
	if _, err := (&Runtime{store: store}).workPromptContext(t.Context(), work); err == nil {
		t.Fatal("unbound old checkpoint accepted")
	}
}

func TestPublicationDoesNotReuseOldAssistantDiagnosis(t *testing.T) {
	cp := runFixture{Messages: []runagent.Item{
		runagent.Text("model", "OLD-DIAGNOSIS"), runagent.Text("user", "CURRENT-REQUEST"), runagent.Text("user", "CURRENT-HANDOFF"),
	}}
	history := publicationHistory(cp)
	raw, _ := json.Marshal(history)
	if bytes.Contains(raw, []byte("OLD-DIAGNOSIS")) || !bytes.Contains(raw, []byte("CURRENT-REQUEST")) || !bytes.Contains(raw, []byte("CURRENT-HANDOFF")) {
		t.Fatal(string(raw))
	}
}
