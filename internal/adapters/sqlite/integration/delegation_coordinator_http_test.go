package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegationCoordinatorKeepsNestedReportsPrivateThroughRestart(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat,
		Mode: chatdata.SessionFork, SourceSessionID: primary.ID, Title: "协调任务冷启验收"})
	sqltest.Require(t, err)

	const (
		rootRequest  = "PRIVATE-ROOT-CONTEXT 等协调核对完成再回报。"
		coordinator  = "COORDINATOR-ASSIGNMENT: complete two checks"
		leafOne      = "LEAF-ASSIGNMENT-ONE: check the first source"
		leafTwo      = "LEAF-ASSIGNMENT-TWO: check the second source"
		reportTwo    = "PRIVATE-LEAF-REPORT-TWO"
		interimDraft = "PRIVATE-COORDINATOR-DRAFT"
		published    = "两项来源均已核对。"
	)
	// Both legs of the private handoff must preserve the entire report, including
	// its tail beyond the former 8,000-byte limit.
	reportOne := strings.Repeat("资料核验", 1300) + "PRIVATE-LEAF-REPORT-ONE"
	finalReport := strings.Repeat("协调汇总", 1300) + "PRIVATE-COORDINATOR-FINAL"
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: fork.ID, Text: rootRequest, Model: "fixture"})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	submitted, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{
		ID: recorderr.NewID(), SessionID: fork.ID, ParentID: parent.ID, Kind: "subagent", Model: "fixture", Text: coordinator,
	})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, parent, "我会核对。", ""))

	var coordinatorCalls, rootCalls, namespaceLoads atomic.Int32
	allowOne := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || len(request.Messages) < 2 {
			http.Error(w, "invalid fixture shape", http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		all, _ := json.Marshal(request.Messages)
		canSpawn, canLoad := false, false
		for _, tool := range request.Tools {
			canLoad = canLoad || tool.Function.Name == discovery.LoadToolNamespace
			if tool.Function.Name == "subagent.spawn" {
				canSpawn = true
			}
		}
		writeText := func(text string) {
			w.Header().Set("Content-Type", "text/event-stream")
			wire, _ := json.Marshal(text)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", wire)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
		switch {
		case last.Content == coordinator && !canSpawn:
			if !canLoad || !strings.Contains(string(all), rootRequest) {
				t.Error("coordinator did not get scoped namespace discovery")
				http.Error(w, "coordinator discovery", http.StatusBadRequest)
				return
			}
			namespaceLoads.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			calls, _ := json.Marshal([]any{map[string]any{"index": 0, "id": "load-subagent", "type": "function", "function": map[string]string{"name": discovery.LoadToolNamespace, "arguments": `{"paths":["subagent"]}`}}})
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":%s}}]}\n\n", calls)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		case last.Content == coordinator || (last.Role == "tool" && strings.HasPrefix(last.Content, "Loaded ")):
			if !canSpawn || !strings.Contains(string(all), rootRequest) {
				t.Error("coordinator did not get the direct delegation contract")
				http.Error(w, "coordinator scope", http.StatusBadRequest)
				return
			}
			calls := make([]any, 0, 2)
			for i, task := range []string{leafOne, leafTwo} {
				args, _ := json.Marshal(map[string]string{"title": fmt.Sprintf("核对资料 %d", i+1), "task": task})
				calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("leaf-%d", i), "type": "function",
					"function": map[string]string{"name": "subagent.spawn", "arguments": string(args)}})
			}
			w.Header().Set("Content-Type", "text/event-stream")
			encoded, _ := json.Marshal(calls)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":%s}}]}\n\n", encoded)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		case last.Role == "tool":
			writeText(interimDraft)
		case last.Content == leafOne || last.Content == leafTwo:
			if canSpawn || strings.Contains(string(all), rootRequest) || strings.Contains(string(all), coordinator) {
				t.Error("grandchild acquired spawning or inherited private conversation context")
				http.Error(w, "leaf scope", http.StatusBadRequest)
				return
			}
			if last.Content == leafOne {
				select {
				case <-r.Context().Done():
					return
				case <-allowOne:
					writeText(reportOne)
				}
			} else {
				writeText(reportTwo)
			}
		case strings.Contains(last.Content, reportOne):
			if canSpawn || !strings.Contains(last.Content, reportTwo) || !strings.Contains(last.Content, coordinator) {
				t.Error("coordinator did not receive both immediate results privately")
				http.Error(w, "coordinator results", http.StatusBadRequest)
				return
			}
			coordinatorCalls.Add(1)
			writeText(finalReport)
		case strings.Contains(last.Content, finalReport):
			if canSpawn || strings.Contains(last.Content, reportOne) || strings.Contains(last.Content, reportTwo) ||
				strings.Contains(last.Content, interimDraft) {
				t.Error("root received nested reports or an intermediate draft")
				http.Error(w, "root privacy", http.StatusBadRequest)
				return
			}
			rootCalls.Add(1)
			decision, _ := json.Marshal(map[string]string{"action": "send", "text": published})
			writeText(string(decision))
		default:
			t.Error("unexpected delegation model request")
			http.Error(w, "unexpected delegation request", http.StatusBadRequest)
		}
	}))
	t.Cleanup(provider.Close)
	start := func() func() {
		runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: provider.URL, Model: "fixture"}, nil, nil, nil, nil)
		runCtx, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			_ = runtime.Run(runCtx)
		}()
		return func() { cancel(); <-stopped }
	}
	stop := start()
	t.Cleanup(stop)
	waitNested := func(label string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
			if ready() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("did not observe %s", label)
	}
	waitNested("parked coordinator and a completed sibling", func() bool {
		var phase string
		var released bool
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT phase,lease_owner_id IS NULL FROM work_items WHERE work_id=?1",
			submitted.ID).Scan(&phase, &released))
		rows, err := s.DelegatedChildren(ctx, submitted)
		sqltest.Require(t, err)
		return phase == transaction.DelegationWaitPhase && released && len(rows) == 2 &&
			(rows[0].State == "completed" || rows[1].State == "completed")
	})
	sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 0)
	stop()
	children, err := s.DelegatedChildren(ctx, submitted)
	sqltest.Require(t, err)
	for _, child := range children {
		if child.State == "running" {
			sqltest.ExpireDelegationLease(t, s, ctx, child.ID)
		}
	}
	close(allowOne)
	t.Cleanup(start())
	waitNested("root publication after the same coordinator was reclaimed", func() bool {
		messages, err := s.Messages(ctx, fork.ID, 25)
		sqltest.Require(t, err)
		return len(messages) == 3 && messages[2].Text == published
	})
	recovered, err := s.WorkByID(ctx, fork.ID, submitted.ID)
	sqltest.Require(t, err)
	if recovered.State != "completed" || recovered.Generation != 2 || recovered.Result != finalReport ||
		coordinatorCalls.Load() != 1 || rootCalls.Load() != 1 || namespaceLoads.Load() != 1 {
		t.Fatalf("coordinator identity or synthesis changed: %s, generation %d, calls %d/%d",
			recovered.State, recovered.Generation, coordinatorCalls.Load(), rootCalls.Load())
	}
	sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
	assertDelegationPublicPrivacy(t, s, ctx, fork.ID, published, leafOne, leafTwo, reportOne, reportTwo, interimDraft, finalReport)
	mainMessages, err := s.Messages(ctx, primary.ID, 25)
	sqltest.Require(t, err)
	if len(mainMessages) != 0 {
		t.Fatalf("nested side conversation produced %d main messages", len(mainMessages))
	}
}
