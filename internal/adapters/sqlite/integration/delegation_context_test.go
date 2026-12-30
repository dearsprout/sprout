package integration_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestDelegationFreezesToolContextAndPrivateFollowups(t *testing.T) {
	s, ctx := sqltest.Database(t)
	foreign, room := delegationFork(t, s, ctx)
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "Research this", Model: "fixture"})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	cp := sqltest.RunFixture{Version: 1, System: "test rules", Messages: []runagent.Item{
		runagent.Text("user", "Read https://example.org/user"),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "search", Name: "browser.search"}, Step: 1}}...),
		runagent.ToolResult("search", 1, toolresult.ToolCompleted, `{"results":[{"url":"https://example.org/observed"}]}`),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "spawn", Name: "subagent.spawn"}, Step: 2}}...),
	}}
	raw, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, raw))
	input := workdata.Submission{ID: recorderr.NewID(), Kind: "subagent", SessionID: room.ID, ParentID: parent.ID, Text: "Check https://example.org/invented", Model: "fixture"}
	child, err := sqltest.SubmitDelegation(s, ctx, parent, input)
	sqltest.Require(t, err)
	var history []runagent.Item
	sqltest.Require(t, json.Unmarshal([]byte(child.InheritedContext), &history))
	if len(history) != 3 || history[1].Calls()[0].Name != "browser.search" || !strings.Contains(child.InheritedSources, "/observed") || strings.Contains(child.InheritedSources, "/invented") {
		t.Fatalf("invalid inherited scope: %+v", child)
	}
	public, err := json.Marshal(child)
	sqltest.Require(t, err)
	if strings.Contains(string(public), "inheritedContext") || strings.Contains(string(public), "/observed") {
		t.Fatalf("private snapshot escaped work view: %s", public)
	}
	cp.Messages = append(cp.Messages, runagent.Text("user", "New source https://example.org/new"))
	raw, err = json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, raw))
	replay, err := sqltest.SubmitDelegation(s, ctx, parent, input)
	sqltest.Require(t, err)
	if replay.InheritedContext != child.InheritedContext || replay.InheritedSources != child.InheritedSources {
		t.Fatal("retry overwrote dispatch snapshot")
	}
	research := input
	research.ID = recorderr.NewID()
	research.DelegationRole = workdata.DelegationPublicResearch
	specialized, err := sqltest.SubmitDelegation(s, ctx, parent, research)
	sqltest.Require(t, err)
	if specialized.InheritedContext != "" || !strings.Contains(specialized.InheritedSources, "/observed") {
		t.Fatal("specialized transcript/source boundary")
	}
	request := recorderr.NewID()
	_, err = sqltest.DelegationInput(s, ctx, parent, child.ID, request, "Also check https://example.org/guessed")
	sqltest.Require(t, err)
	// A committed input receipt is replayable even if a later parent checkpoint
	// cannot be decoded. The transaction must still recheck ownership and lease.
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, json.RawMessage(`{"version":999}`)))
	_, err = sqltest.DelegationInput(s, ctx, parent, child.ID, request, "Also check https://example.org/guessed")
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, raw))
	_, err = sqltest.DelegationInput(s, ctx, parent, child.ID, request, "Also check https://example.org/guessed")
	sqltest.Require(t, err)
	if _, err = sqltest.DelegationInput(s, ctx, parent, child.ID, request, "different"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("idempotency: %v", err)
	}
	inputs, err := s.WorkInputs(ctx, child, 0)
	sqltest.Require(t, err)
	if len(inputs) != 1 || !strings.Contains(strings.Join(inputs[0].SourceURLs, " "), "/new") || strings.Contains(strings.Join(inputs[0].SourceURLs, " "), "/guessed") {
		t.Fatalf("follow-up sources: %+v", inputs)
	}
	_, found, err := sqltest.RecoverDelegation(s, ctx, parent, request, child.ID, "Also check https://example.org/guessed")
	sqltest.Require(t, err)
	if !found {
		t.Fatal("follow-up not recoverable")
	}
	if _, _, err := sqltest.RecoverDelegation(s, ctx, parent, request, child.ID, "changed"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("recovery accepted changed payload: %v", err)
	}
	wrong := parent
	wrong.SessionID = foreign.ID
	if _, _, err = sqltest.RecoverDelegation(s, ctx, wrong, request, child.ID, "Also check https://example.org/guessed"); err != nil {
		t.Fatal(err)
	}
	messages, err := s.Messages(ctx, room.ID, 100)
	sqltest.Require(t, err)
	for _, message := range messages {
		if strings.Contains(message.Text, "Also check") {
			t.Fatal("private parent input created a user bubble")
		}
	}
	_, err = s.SubmitWorkInput(ctx, room.ID, child.ID, recorderr.NewID(), "User adds https://example.org/direct-user")
	sqltest.Require(t, err)
	inputs, err = s.WorkInputs(ctx, child, 0)
	sqltest.Require(t, err)
	if !strings.Contains(strings.Join(inputs[len(inputs)-1].SourceURLs, " "), "/direct-user") {
		t.Fatal("actual user input lost URL authority")
	}
	if _, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "public", InheritedSources: `["https://forged.example"]`}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("public source injection: %v", err)
	}
}
