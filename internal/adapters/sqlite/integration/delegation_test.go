package integration_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestDelegationFanoutReplaysOnceInInitiatingFork(t *testing.T) {
	for _, parentFirst := range []bool{true, false} {
		label := "children-first"
		if parentFirst {
			label = "parent-first"
		}
		t.Run(label, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			source, fork := delegationFork(t, s, ctx)
			parent := submitDelegationFixture(t, s, ctx, workdata.Submission{
				SessionID: fork.ID, Model: "foreground-fixture", Text: "Find two facts in parallel",
			})
			parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
			markers := [4]string{"PRIVATE OBJECTIVE ALPHA", "PRIVATE OBJECTIVE BETA", "PRIVATE REPORT ALPHA", "PRIVATE FAILURE BETA"}
			children := make([]workdata.Work, 2)
			for index := range children {
				child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{
					ID: recorderr.NewID(), SessionID: fork.ID, ParentID: parent.ID,
					Kind: "subagent", Model: "background-fixture", Text: markers[index],
				})
				sqltest.Require(t, err)
				children[index] = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			}
			if parentFirst {
				sqltest.Require(t, s.Finish(ctx, parent, "I'll check both.", ""))
			}
			sqltest.Require(t, s.Finish(ctx, children[0], markers[2], ""))
			sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 0)
			sqltest.Require(t, s.Finish(ctx, children[1], "", markers[3]))
			if !parentFirst {
				sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 0)
				sqltest.Require(t, s.Finish(ctx, parent, "I'll check both.", ""))
			}
			next := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
			if next.SessionID != fork.ID || next.Model != parent.Model || next.State != "queued" || !next.DelegationContinuation {
				t.Fatalf("continuation route = %+v", next)
			}
			if _, err := s.WorkByID(ctx, source.ID, next.ID); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("continuation visible in another session: %v", err)
			}
			results, err := s.DelegatedResults(ctx, next)
			sqltest.Require(t, err)
			if len(results) != 2 || results[0].ID != children[0].ID || results[0].Result != markers[2] ||
				results[1].ID != children[1].ID || results[1].Error != markers[3] {
				t.Fatalf("private results = %+v", results)
			}
			for index, child := range children {
				var recipient string
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT metadata_json->>'delegationRecipientId' FROM work_items WHERE work_id=?1", child.ID).Scan(&recipient))
				if recipient != parent.ID || results[index].Text != markers[index] {
					t.Fatalf("child %s lost its private request scope: %q", child.ID, recipient)
				}
			}
			foreign := next
			foreign.SessionID = source.ID
			if _, err := s.DelegatedResults(ctx, foreign); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("cross-session result lookup = %v", err)
			}

			resumed := sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
			sqltest.ExpireDelegationLease(t, s, ctx, resumed.ID)
			reclaimed := sqltest.ClaimDelegationFixture(t, s, ctx, resumed.ID)
			if reclaimed.Generation != resumed.Generation+1 {
				t.Fatalf("generation did not change: %d -> %d", resumed.Generation, reclaimed.Generation)
			}
			if err := s.Finish(ctx, resumed, "stale synthesis", ""); !errors.Is(err, job.ErrLease) {
				t.Fatalf("stale continuation settled: %v", err)
			}
			const answer = "One parent synthesis for both outcomes."
			sqltest.Require(t, s.Finish(ctx, reclaimed, answer, ""))
			for _, child := range children {
				if err := s.Finish(ctx, child, "replayed child", ""); !errors.Is(err, job.ErrLease) {
					t.Fatalf("settled child replay = %v", err)
				}
			}
			sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
			messages, err := s.Messages(ctx, fork.ID, 100)
			sqltest.Require(t, err)
			want := []string{parent.Text, "I'll check both.", answer}
			messagesText := make([]string, 0, len(messages))
			for _, message := range messages {
				messagesText = append(messagesText, message.Text)
			}
			if !slices.Equal(messagesText, want) {
				t.Fatalf("history contains extra or misplaced bubbles: %q", messagesText)
			}
			assertDelegationPublicPrivacy(t, s, ctx, fork.ID, answer, markers[:]...)
		})
	}
}

func TestDelegationInterruptedToolRecoversCommittedChildAndCancelSettles(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, fork := delegationFork(t, s, ctx)
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{
		SessionID: fork.ID, Model: "foreground-fixture", Text: "Delegate then cancel one check",
	})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)

	calls := 0
	registry := toolspkg.New(s, nil, nil, nil, nil, nil,
		toolspkg.WithSubagentModel(func(context.Context, string) (string, error) {
			calls++
			if calls > 1 {
				return "", errors.New("the original child model is no longer configured")
			}
			return "background-fixture", nil
		}))
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"核对信息","task":"CANCEL PRIVATE OBJECTIVE"}`, ID: "provider-call", Name: "subagent.spawn"}, Step: 2}
	var child workdata.Work
	sqltest.Require(t, json.Unmarshal([]byte(sqltest.Invoke(registry, ctx, parent, call)), &child))
	if child.ID == "" || child.ParentID != parent.ID || child.State != "queued" {
		t.Fatalf("spawn receipt = %+v", child)
	}
	stored, err := s.WorkByID(ctx, fork.ID, child.ID)
	sqltest.Require(t, err)
	if stored.DelegationRecipientID != parent.ID || stored.DelegationTitle != "核对信息" {
		t.Fatalf("original dispatch missing: %+v", stored)
	}
	sqltest.ExpireDelegationLease(t, s, ctx, parent.ID)
	resumed := sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	if resumed.Generation != parent.Generation+1 {
		t.Fatal("parent did not reclaim its lease")
	}
	receipt, found, err := registry.RecoverInterruptedDelegation(ctx, resumed, call)
	sqltest.Require(t, err)
	var recovered workdata.Work
	sqltest.Require(t, json.Unmarshal([]byte(receipt), &recovered))
	if !found || recovered.ID != child.ID || calls != 1 {
		t.Fatalf("committed child recovery found=%t calls=%d: %+v", found, calls, recovered)
	}
	changed := call
	changed.Arguments = strings.Replace(call.Arguments, "核对信息", "不同标题", 1)
	if _, found, err := registry.RecoverInterruptedDelegation(ctx, resumed, changed); err != nil || found {
		t.Fatalf("changed title matched committed receipt: found=%t err=%v", found, err)
	}
	changed.Arguments = strings.Replace(call.Arguments, "CANCEL PRIVATE OBJECTIVE", "another task", 1)
	if _, found, err := registry.RecoverInterruptedDelegation(ctx, resumed, changed); err != nil || found {
		t.Fatalf("changed payload matched committed receipt: found=%t err=%v", found, err)
	}
	wrongRound := call
	wrongRound.Step++
	if _, found, err := registry.RecoverInterruptedDelegation(ctx, resumed, wrongRound); err != nil || found {
		t.Fatalf("wrong tool round matched committed receipt: found=%t err=%v", found, err)
	}
	late := workdata.Submission{
		ID: recorderr.NewID(), SessionID: fork.ID, Kind: "subagent", ParentID: parent.ID,
		Text: "late dispatch", Model: "background-fixture",
	}
	if _, err := sqltest.SubmitDelegation(s, ctx, parent, late); !errors.Is(err, job.ErrLease) {
		t.Fatalf("stale parent generation dispatched: %v", err)
	}
	sqltest.Require(t, s.Finish(ctx, resumed, "The check started.", ""))
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	sqltest.Require(t, s.CancelWork(ctx, child.ID))
	sqltest.Require(t, s.CancelWork(ctx, child.ID))
	if err := s.Finish(ctx, child, "late result after cancellation", ""); !errors.Is(err, job.ErrLease) {
		t.Fatalf("cancelled lease still accepted result: %v", err)
	}
	next := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
	results, err := s.DelegatedResults(ctx, next)
	sqltest.Require(t, err)
	if len(results) != 1 || results[0].ID != child.ID || results[0].State != "cancelled" {
		t.Fatalf("cancelled child did not settle: %+v", results)
	}
	next = sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
	const answer = "The check was cancelled."
	sqltest.Require(t, s.Finish(ctx, next, answer, ""))
	assertDelegationPublicPrivacy(t, s, ctx, fork.ID, answer, "CANCEL PRIVATE OBJECTIVE", "late result after cancellation")
}

func TestDelegationReceiptAndFollowupKeepSeparateLineages(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, fork := delegationFork(t, s, ctx)
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{
		SessionID: fork.ID, Model: "foreground-fixture", Text: "Follow up the completed child",
	})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	const formerTask = "Check the references"
	spawn := rttool.Call{ToolCall: llm.ToolCall{Arguments: "{\"task\":\"Check the references\"}", ID: "untitled-spawn", Name: "subagent.spawn"}, Step: 1}
	digest := workdata.ToolExecutionDigest(parent.ID, spawn.ID, spawn.Step)
	original, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{
		ID: hex.EncodeToString(digest[:16]), SessionID: fork.ID, ParentID: parent.ID,
		Kind: "subagent", Model: "former-model", Text: formerTask, DelegationTitle: "核对引用",
	})
	sqltest.Require(t, err)
	original = sqltest.ClaimDelegationFixture(t, s, ctx, original.ID)
	const oldResult = "PRIVATE ORIGINAL RESULT"
	sqltest.Require(t, s.Finish(ctx, original, oldResult, ""))

	resolves := 0
	registry := toolspkg.New(s, nil, nil, nil, nil, nil,
		toolspkg.WithSubagentModel(func(context.Context, string) (string, error) {
			resolves++
			return "current-model", nil
		}))
	initialRecovery, found, err := registry.RecoverInterruptedDelegation(ctx, parent, spawn)
	sqltest.Require(t, err)
	if found || resolves != 0 || initialRecovery != "" {
		t.Fatal("an untitled call cannot satisfy the current dispatch contract")
	}
	var old workdata.Work
	lookup := rttool.Call{ToolCall: llm.ToolCall{Name: "subagent.list", Arguments: `{"id":"` + original.ID + `"}`}}
	sqltest.Require(t, json.Unmarshal([]byte(sqltest.Invoke(registry, ctx, parent, lookup)), &old))
	if old.ID != original.ID || old.Text != formerTask || old.Result != oldResult {
		t.Fatal("completed task detail not found")
	}
	const nextTask = "PRIVATE FOLLOWUP"
	args, err := json.Marshal(map[string]string{"id": original.ID, "message": nextTask})
	sqltest.Require(t, err)
	send := rttool.Call{ToolCall: llm.ToolCall{Arguments: string(args), ID: "followup", Name: "subagent.send"}, Step: 2}
	var followup workdata.Work
	sqltest.Require(t, json.Unmarshal([]byte(sqltest.Invoke(registry, ctx, parent, send)), &followup))
	if followup.ID != original.ID {
		t.Fatal("续做应返回原编号")
	}
	nextDigest := workdata.ToolExecutionDigest(parent.ID, send.ID, send.Step)
	followup, err = s.WorkByID(ctx, fork.ID, hex.EncodeToString(nextDigest[:16]))
	sqltest.Require(t, err)
	if followup.PreviousRunID != original.ID || followup.ParentID != parent.ID || followup.DelegationRecipientID != parent.ID || followup.Text != nextTask || followup.DelegationTitle != original.DelegationTitle {
		t.Fatalf("follow-up lost context or delivery attribution: %+v", followup)
	}
	rawFollowupReceipt, found, err := registry.RecoverInterruptedDelegation(ctx, parent, send)
	sqltest.Require(t, err)
	var recovered workdata.Work
	sqltest.Require(t, json.Unmarshal([]byte(rawFollowupReceipt), &recovered))
	if !found || recovered.ID != followup.TaskID() || resolves != 1 {
		t.Fatalf("follow-up replay spawned or picked a model: found=%t resolves=%d work=%+v", found, resolves, recovered)
	}

	// Cancellation of the initiating root must not make a child reopen the turn.
	sqltest.Require(t, s.CancelWork(ctx, parent.ID))
	followup = sqltest.ClaimDelegationFixture(t, s, ctx, followup.ID)
	const returned = "PRIVATE REPORT AFTER PARENT CANCEL"
	sqltest.Require(t, s.Finish(ctx, followup, returned, ""))
	sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 0)
	assertDelegationPublicPrivacy(t, s, ctx, fork.ID, parent.Text, oldResult, nextTask, returned)
}

func delegationFork(t *testing.T, s *sqlite.Store, ctx context.Context) (chatdata.Session, chatdata.Session) {
	t.Helper()
	source, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "Delegation source fixture"})
	sqltest.Require(t, err)
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{
		Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: source.ID, Title: "Isolated delegated fork fixture",
	})
	sqltest.Require(t, err)
	return source, fork
}

func submitDelegationFixture(t *testing.T, s *sqlite.Store, ctx context.Context, input workdata.Submission) workdata.Work {
	t.Helper()
	work, err := s.Submit(ctx, input)
	sqltest.Require(t, err)
	return work
}

type boundedDelegationSSE struct {
	*httptest.ResponseRecorder
	cancel  context.CancelFunc
	flushes int
}

func (w *boundedDelegationSSE) Flush() {
	w.ResponseRecorder.Flush()
	w.flushes++
	if w.flushes == 2 {
		w.cancel()
	}
}

func assertDelegationPublicPrivacy(t *testing.T, s *sqlite.Store, ctx context.Context, sessionID, answer string, private ...string) {
	t.Helper()
	api := server.New(s, server.Config{})
	path := "/api/v1/sessions/" + sessionID
	// Work is private runtime state; its former public projection must stay gone.
	removed := httptest.NewRecorder()
	api.ServeHTTP(removed, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path+"/work", nil))
	if removed.Code != http.StatusNotFound {
		t.Fatalf("removed work endpoint returned %d", removed.Code)
	}
	// The replacement is an activity read model, not the synthesized chat reply.
	activities := httptest.NewRecorder()
	api.ServeHTTP(activities, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/v1/activity", nil))
	var list activitydata.List
	if activities.Code != http.StatusOK || json.Unmarshal(activities.Body.Bytes(), &list) != nil {
		t.Fatalf("activity read failed: %d %s", activities.Code, activities.Body.String())
	}
	for _, marker := range private {
		if strings.Contains(activities.Body.String(), marker) {
			t.Fatalf("activity list exposed private data %q", marker)
		}
	}
	for _, suffix := range []string{"/messages", "/events"} {
		recorder := httptest.NewRecorder()
		requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		var writer http.ResponseWriter = recorder
		var bounded *boundedDelegationSSE
		if suffix == "/events" {
			bounded = &boundedDelegationSSE{ResponseRecorder: recorder, cancel: cancel}
			writer = bounded
		}
		api.ServeHTTP(writer, httptest.NewRequestWithContext(requestCtx, http.MethodGet, "http://localhost"+path+suffix, nil))
		cancel()
		body := recorder.Body.String()
		if recorder.Code != http.StatusOK || !strings.Contains(body, answer) {
			t.Fatalf("%s did not carry the synthesized answer: %d %s", suffix, recorder.Code, body)
		}
		if bounded != nil && bounded.flushes != 2 {
			t.Fatalf("the real SSE replay did not finish its first page: %s", body)
		}
		for _, marker := range private {
			if strings.Contains(body, marker) {
				t.Fatalf("%s exposed private data %q", suffix, marker)
			}
		}
		if strings.Contains(body, "\"delegationRecipientId\"") || strings.Contains(body, "\"delegationContinuation\"") {
			t.Fatalf("%s exported routing metadata", suffix)
		}
	}
}

func TestFailedDelegationPublicationNotifiesOnceWithoutPrivateReport(t *testing.T) {
	s, ctx := sqltest.Database(t)
	source, fork := delegationFork(t, s, ctx)
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: fork.ID, Text: "news", Model: "fixture"})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: fork.ID, ParentID: parent.ID, Kind: "subagent", Model: "fixture", Text: "PRIVATE TASK"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	sqltest.Require(t, s.Finish(ctx, parent, "Checking.", ""))
	sqltest.Require(t, s.Finish(ctx, child, "", "PRIVATE FAILURE"))
	next := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
	next = sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
	const notice = "后台结果未能送达，任务已结束。"
	sqltest.Require(t, s.Finish(ctx, next, notice, "invalid publication decision"))
	saved, err := s.WorkByID(ctx, fork.ID, next.ID)
	sqltest.Require(t, err)
	if saved.State != "failed" {
		t.Fatal("notification disguised failed work as success")
	}
	if err := s.Finish(ctx, next, notice, "invalid publication decision"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("terminal replay: %v", err)
	}
	messages, err := s.Messages(ctx, fork.ID, 100)
	sqltest.Require(t, err)
	count := 0
	for _, m := range messages {
		if m.Text == notice {
			count++
		}
		if strings.Contains(m.Text, "PRIVATE") {
			t.Fatal("private report leaked")
		}
	}
	if count != 1 {
		t.Fatalf("notice count=%d", count)
	}
	messages, err = s.Messages(ctx, source.ID, 100)
	sqltest.Require(t, err)
	for _, m := range messages {
		if m.Text == notice {
			t.Fatal("cross-session notice")
		}
	}
}
