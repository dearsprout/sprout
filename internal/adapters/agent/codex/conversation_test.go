package codex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/codex"
	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type conversation struct {
	t                                *testing.T
	ctx                              context.Context
	db                               *sqlite.Store
	driver                           codex.Driver
	room, model, name, base, dynamic string
	cold, once                       bool
	evidenceRun                      string
	specs                            []external.ThreadSpec
	inputs                           [][]string
	tails                            []string
	configure                        func(*agent.Agent)
	first                            time.Duration
}
type tracedThread struct {
	external.Thread
	c *conversation
}

func (c *conversation) ReplacesInstructions() bool { return !c.cold && c.driver.ReplacesInstructions() }
func (c *conversation) Open(ctx context.Context, s external.ThreadSpec) (external.Thread, error) {
	c.specs = append(c.specs, s)
	th, err := c.driver.Open(ctx, s)
	if err != nil {
		return nil, err
	}
	return tracedThread{th, c}, nil
}
func (t tracedThread) Prompt(ctx context.Context, in external.Input) (<-chan external.Event, error) {
	var sent []string
	for _, m := range in.Messages {
		sent = append(sent, m.Text())
	}
	if in.Instruction != "" {
		if len(sent) == 0 || sent[len(sent)-1] != in.Instruction {
			t.c.t.Fatal("missing trusted tail")
		}
		sent = sent[:len(sent)-1]
	}
	t.c.tails = append(t.c.tails, in.Instruction)
	t.c.inputs = append(t.c.inputs, sent)
	return t.Thread.Prompt(ctx, in)
}

func syntheticChat(t *testing.T) *conversation {
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	return &conversation{t: t, ctx: ctx, db: s, room: room.ID, name: "test", model: "durable", base: "base-current", dynamic: "dynamic-current"}
}

func newConversation(t *testing.T, real bool) *conversation {
	c := syntheticChat(t)
	if real {
		c.driver, c.ctx = live(t)
		c.model = testModel
		c.base = "Synthetic memory test. Answer only the last question in a single word or code. Use NONE for unknown information. No tools."
		c.dynamic = ""
	} else {
		t.Setenv("HOME", t.TempDir())
		path, err := os.Executable()
		sqltest.Require(t, err)
		c.driver = codex.Driver{Home: filepath.Join(t.TempDir(), "private"), Path: path}
	}
	return c
}
func (c *conversation) restart() {
	c.db.Close()
	db, err := sqlite.Open(c.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(c.t, err)
	sqltest.Require(c.t, db.Migrate(c.ctx))
	c.db = db
	c.t.Cleanup(db.Close)
}
func (c *conversation) add(text string) {
	sqltest.Require(c.t, c.db.Write(c.ctx, func(tx *common.Tx) error {
		return transaction.AppendEvent(c.ctx, tx, c.room, "", "message.created", text, "assistant", nil)
	}))
}
func (c *conversation) claim(text string) workdata.Work {
	c.t.Helper()
	w, err := c.db.Submit(c.ctx, workdata.Submission{SessionID: c.room, Text: text, Model: c.model})
	sqltest.Require(c.t, err)
	return sqltest.ClaimDelegationFixture(c.t, c.db, c.ctx, w.ID)
}
func (c *conversation) run(w workdata.Work) (agent.RunResult, error) {
	history, err := c.db.HistoryForWork(c.ctx, w, 120)
	if err != nil {
		return agent.RunResult{}, err
	}
	a := &agent.Agent{ID: "test", Model: agent.Model{Ref: c.model, Thinking: "low"}, Prompts: []prompt.Block{{Body: c.base}}, Budget: agent.Budget{MaxAttempts: 3, MaxSteps: 3},
		Dynamic: []prompt.Dynamic{func(context.Context, prompt.RenderInput) (string, error) { return c.dynamic, nil }}}
	if c.configure != nil {
		c.configure(a)
	}
	in := agent.RunInput{RunID: w.ID, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, History: workdata.ConversationHistory(history), Input: []agent.Item{agent.Text("user", w.Text)}}
	if !c.once {
		in.Thread = workdata.ThreadInput(c.room, history)
		if c.evidenceRun != "" {
			in.Thread.EvidenceRun = c.evidenceRun
			in.Input = append([]agent.Item{agent.Text("system", "prior action summary").WithTrustedInstruction(true)}, in.Input...)
		}
	}
	runner := external.NewRunner(external.Deps{Name: c.name, Driver: c, Server: toolserver.Server{}, Log: c.db})
	start := time.Now()
	c.first = 0
	return runner.Run(c.ctx, a, in, func(e agent.Event) error {
		if e.Kind == agent.TextDelta && e.Text != "" && c.first == 0 {
			c.first = time.Since(start)
		}
		return nil
	})
}

type turnResult struct {
	id, answer string
	sent       []string
	usage      llm.Usage
}

func (c *conversation) ask(question string) turnResult {
	c.t.Helper()
	w := c.claim(question)
	start := time.Now()
	out, err := c.run(w)
	sqltest.Require(c.t, err)
	answer := out.Final[0].Text()
	sqltest.Require(c.t, c.db.Finish(c.ctx, w, answer, ""))
	cp, _, _, err := c.db.Load(c.ctx, w.ID)
	sqltest.Require(c.t, err)
	var resume struct{ ThreadID string }
	sqltest.Require(c.t, json.Unmarshal(cp.Resume, &resume))
	sent := c.inputs[len(c.inputs)-1]
	c.t.Logf("turn=%d messages=%d text_bytes=%d input=%d cached=%d output=%d first=%v elapsed=%v answer=%q", len(c.inputs), len(sent), len(strings.Join(sent, "")), out.Usage.InputTokens, out.Usage.CachedInputTokens, out.Usage.OutputTokens, c.first, time.Since(start), answer)
	return turnResult{resume.ThreadID, answer, sent, out.Usage}
}
func (c *conversation) deleteFirst() {
	msgs, err := c.db.Messages(c.ctx, c.room, 100)
	sqltest.Require(c.t, err)
	for _, m := range msgs {
		if m.Role == "user" {
			sqltest.Require(c.t, c.db.DeleteMessage(c.ctx, c.room, m.ID))
			return
		}
	}
	c.t.Fatal("missing message")
}

func TestLiveConversation(t *testing.T) {
	if os.Getenv("SPROUT_CODEX_LIVE") != "1" {
		t.Skip("requires SPROUT_CODEX_LIVE=1")
	}
	c := newConversation(t, true)
	c.add("Synthetic reference list of unused shelf designations for a fictional warehouse. " + strings.Repeat("North shelf; South shelf; East shelf; West shelf. ", 20))
	one := c.ask("The temporary depot label is MAPLE73. Please remember it for this conversation. Respond OK without repeating the label.")
	two := c.ask("First letter of the depot label?")
	c.restart()
	three := c.ask("Final digit of that label?")
	c.add("An independent report says the assigned dock is 419.")
	four := c.ask("Assigned dock number?")
	c.deleteFirst()
	five := c.ask("What was the exact temporary depot label? If absent, reply NONE.")
	for i, r := range []turnResult{one, two, three, four, five} {
		if strings.TrimSpace(r.answer) != []string{"OK", "M", "3", "419", "NONE"}[i] || (i < 4) != (r.id == one.id) {
			t.Errorf("unexpected answer or continuity at %d", i+1)
		}
	}
	if len(two.sent) != 1 || len(three.sent) != 1 || len(four.sent) != 2 || strings.Contains(strings.Join(five.sent, ""), "MAPLE73") {
		t.Error("incorrect history window")
	}
}

func TestConversation(t *testing.T) {
	c := newConversation(t, false)
	a := c.ask("one")
	c.base, c.dynamic = "base-replaced", "dynamic-new"
	b := c.ask("two")
	c.restart()
	c.add("late note")
	d := c.ask("three")
	if a.id != b.id || a.id != d.id || !slices.Equal(b.sent, []string{"two"}) || !slices.Equal(d.sent, []string{"late note", "three"}) || b.usage.InputTokens != 100 || d.usage.CachedInputTokens != 20 || c.specs[1].System != "base-replaced" || !strings.Contains(c.tails[1], "dynamic-new") || c.tails[2] != "" {
		t.Fatal(a, b, d, c.specs)
	}
	c.name = "another"
	other := c.ask("external")
	c.name = "test"
	e := c.ask("four")
	if other.id == a.id || e.id != a.id || !slices.Equal(e.sent, []string{"external", "answer", "four"}) {
		t.Fatal(e)
	}
	c.deleteFirst()
	f := c.ask("five")
	if f.id == a.id || !strings.Contains(c.tails[len(c.tails)-1], "dynamic-new") || slices.Contains(f.sent, "one") || !slices.Contains(f.sent, "two") {
		t.Fatal(f)
	}
	_, err := c.db.Pool.ExecContext(c.ctx, `UPDATE messages SET body='corrected' WHERE body='two'`)
	sqltest.Require(t, err)
	g := c.ask("six")
	if g.id == f.id || !slices.Contains(g.sent, "corrected") {
		t.Fatal(g)
	}
	h := c.ask("overflow")
	if h.id == g.id || len(h.sent) < 2 || h.usage.InputTokens != 100 || !strings.Contains(c.tails[len(c.tails)-1], "dynamic-new") {
		t.Fatal(h)
	}
	sqltest.Require(t, c.driver.Delete(c.ctx, c.model, h.id))
	sqltest.Require(t, c.driver.Delete(c.ctx, c.model, h.id))
	j := c.ask("seven")
	if j.id == h.id || len(j.sent) < 2 || !strings.Contains(c.tails[len(c.tails)-1], "dynamic-new") {
		t.Fatal(j)
	}
	for i := 0; i < 14; i++ {
		c.add(fmt.Sprint("notice", i))
	}
	k := c.ask("eight")
	if k.id == j.id || len(k.sent) != 14 || !strings.Contains(k.sent[0], "excerpts") {
		t.Fatal(k)
	}
}

func TestConversationLifetime(t *testing.T) {
	c := newConversation(t, false)
	primary := c.room
	first := c.ask("original")
	fork, err := c.db.CreateSession(c.ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: primary})
	sqltest.Require(t, err)
	c.room = fork.ID
	side := c.ask("side")
	if side.id == first.id || len(side.sent) < 2 {
		t.Fatal(side)
	}
	for _, v := range []bool{true, false} {
		_, err = c.db.ChangeSession(c.ctx, c.room, chatdata.SessionChange{Archived: &v})
		sqltest.Require(t, err)
	}
	restored := c.ask("restored")
	if restored.id == side.id {
		t.Fatal("reused archived binding")
	}
	sqltest.Require(t, c.db.DeleteSession(c.ctx, c.room))
	rows, err := c.db.RetiredThreads(c.ctx, time.Now().Add(-24*time.Hour))
	sqltest.Require(t, err)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, r := range rows {
		if r.ID == first.id {
			t.Fatal("retired parent")
		}
		sqltest.Require(t, c.driver.Delete(c.ctx, r.Model, r.ID))
		sqltest.Require(t, c.db.ForgetThread(c.ctx, r.Runtime, r.Model, r.ID))
	}
	c.room = primary
	again := c.ask("after fork")
	if again.id != first.id {
		t.Fatal(again)
	}
	c.dynamic = ""
	c.once = true
	temp := c.ask("one-shot")
	c.once = false
	c.dynamic = "dynamic-current"
	rows, err = c.db.RetiredThreads(c.ctx, time.Now().Add(-time.Hour))
	sqltest.Require(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	rows, err = c.db.RetiredThreads(c.ctx, time.Now().Add(time.Hour))
	sqltest.Require(t, err)
	if len(rows) != 1 || rows[0].ID != temp.id {
		t.Fatal(rows)
	}
}

func TestConversationBusyAndVoice(t *testing.T) {
	c := newConversation(t, false)
	first := c.ask("first")
	release, ok := c.db.TryThread(c.name, c.room)
	if !ok {
		t.Fatal("unexpected lock")
	}
	c.dynamic = ""
	busy := c.ask("parallel")
	if busy.id == first.id {
		t.Fatal("shared thread despite reservation")
	}
	release()
	call := voice.Session{SessionID: c.room, CallID: record.NewID()}
	sqltest.Require(t, c.db.BeginVoiceTranscript(c.ctx, call, voice.Context{}))
	sqltest.Require(t, c.db.ApplyVoiceTranscript(c.ctx, call, voice.Event{ID: "a1", Type: "assistant.delta", ItemID: "a", ResponseID: "r", Text: "draft"}))
	next := c.ask("next")
	if next.id != first.id || !slices.Equal(next.sent, []string{"parallel", "answer", "next"}) {
		t.Fatal(next)
	}
	sqltest.Require(t, c.db.ApplyVoiceTranscript(c.ctx, call, voice.Event{ID: "a2", Type: "assistant.final", ItemID: "a", ResponseID: "r", Text: "final transcript"}))
	sqltest.Require(t, c.db.EndVoiceTranscript(c.ctx, call))
	after := c.ask("after call")
	if after.id != first.id || !slices.Equal(after.sent, []string{"final transcript", "after call"}) {
		t.Fatal(after)
	}
	c.cold = true
	c.dynamic = "changed"
	last := c.ask("new policy")
	if last.id == first.id || len(last.sent) < 2 {
		t.Fatal(last)
	}
	c.model = "durable-replacement"
	if c.ask("new model").id == last.id {
		t.Fatal("shared across models")
	}
}

func TestConversationAtomicAck(t *testing.T) {
	c := newConversation(t, false)
	one := c.ask("first")
	c.add("late update")
	c.dynamic = "replaced-before-interrupt"
	w := c.claim("second")
	_, err := c.db.Pool.ExecContext(c.ctx, `CREATE TRIGGER reject_sync BEFORE UPDATE OF checkpoint_json ON external_threads WHEN NEW.checkpoint_json IS NOT OLD.checkpoint_json BEGIN SELECT RAISE(ABORT,'lost commit'); END`)
	sqltest.Require(t, err)
	if _, err = c.run(w); err == nil {
		t.Fatal("ack write should fail")
	}
	r, err := c.db.LookupThread(c.ctx, c.name, c.room)
	sqltest.Require(t, err)
	cp, _, _, err := c.db.Load(c.ctx, w.ID)
	sqltest.Require(t, err)
	var resume struct {
		Full      bool
		Fragments map[string]string
	}
	sqltest.Require(t, json.Unmarshal(cp.Resume, &resume))
	if len(r.Position.Fragments) != 1 || r.Position.Fragments["0"] != resume.Fragments["0"] || !resume.Full || r.Position.RunID == w.ID || r.ID != one.id || len(r.Position.Seen) != 0 {
		t.Fatal("partial ack", r, resume)
	}
	_, err = c.db.Pool.ExecContext(c.ctx, "DROP TRIGGER reject_sync")
	sqltest.Require(t, err)
	c.restart()
	out, err := c.run(w)
	sqltest.Require(t, err)
	sqltest.Require(t, c.db.Finish(c.ctx, w, out.Final[0].Text(), ""))
	last := c.inputs[len(c.inputs)-1]
	if !strings.Contains(c.tails[len(c.tails)-1], c.dynamic) || !slices.Contains(last, "late update") || !slices.Contains(last, "second") {
		t.Fatal("lost input", last)
	}
	if c.specs[len(c.specs)-1].ThreadID != "" {
		t.Fatal("ambiguous input replayed on same thread")
	}
	if follow := c.ask("third"); c.tails[len(c.tails)-1] != "" || !slices.Equal(follow.sent, []string{"third"}) {
		t.Fatal(follow)
	}
}

func TestInterruptedHistoryWithdrawal(t *testing.T) {
	c := newConversation(t, false)
	c.ask("withdraw me")
	c.add("public")
	w := c.claim("continue")
	_, err := c.db.Pool.ExecContext(c.ctx, `CREATE TRIGGER stop_after_ack BEFORE UPDATE OF checkpoint_json ON external_threads WHEN NEW.checkpoint_json->>'Usage' <> OLD.checkpoint_json->>'Usage' BEGIN SELECT RAISE(ABORT,'stop'); END`)
	sqltest.Require(t, err)
	if _, err = c.run(w); err == nil {
		t.Fatal("expected interruption")
	}
	_, err = c.db.Pool.ExecContext(c.ctx, "DROP TRIGGER stop_after_ack")
	sqltest.Require(t, err)
	c.deleteFirst()
	c.restart()
	_, err = c.run(w)
	sqltest.Require(t, err)
	last := c.inputs[len(c.inputs)-1]
	if slices.Contains(last, "withdraw me") || !slices.Contains(last, "public") || !slices.Contains(last, "continue") {
		t.Fatal("stale input", last)
	}
}

func TestConversationEvidenceAndReset(t *testing.T) {
	c := newConversation(t, false)
	first := c.ask("repeat")
	rec, err := c.db.LookupThread(c.ctx, c.name, c.room)
	sqltest.Require(t, err)
	c.evidenceRun = rec.Owner
	if again := c.ask("repeat"); again.id != first.id || !slices.Equal(again.sent, []string{"repeat"}) {
		t.Fatal(again)
	}
	c.evidenceRun = "unseen"
	if next := c.ask("follow"); !slices.Equal(next.sent, []string{"prior action summary", "follow"}) {
		t.Fatal(next)
	}
	sqltest.Require(t, c.db.ResetUserState(c.ctx))
	rows, err := c.db.RetiredThreads(c.ctx, time.Now().Add(-24*time.Hour))
	sqltest.Require(t, err)
	if len(rows) != 1 || rows[0].ID != first.id {
		t.Fatal(rows)
	}
	room, err := c.db.EnsurePrimarySession(c.ctx)
	sqltest.Require(t, err)
	c.room, c.evidenceRun = room.ID, ""
	fresh := c.ask("fresh")
	if fresh.id == first.id || !slices.Equal(fresh.sent, []string{"fresh"}) {
		t.Fatal(fresh)
	}
}

func TestConversationFragments(t *testing.T) {
	c := newConversation(t, false)
	optional, warning := "optional-value", ""
	c.configure = func(a *agent.Agent) {
		a.AddDynamic(agent.Fragment{ID: "optional"}, func(context.Context, prompt.RenderInput) (string, error) { return optional, nil })
		a.AddDynamic(agent.Fragment{ID: "limit", EachTurn: true}, func(context.Context, prompt.RenderInput) (string, error) { return warning, nil })
		a.AddDynamic(agent.Fragment{ID: "catalog"}, func(context.Context, prompt.RenderInput) (string, error) { return "stable-value", nil })
	}
	first := c.ask("one")
	assert := func(required, absent []string) {
		t.Helper()
		tail := c.tails[len(c.tails)-1]
		for _, s := range required {
			if !strings.Contains(tail, s) {
				t.Fatalf("missing %q in %q", s, tail)
			}
		}
		for _, s := range absent {
			if strings.Contains(tail, s) {
				t.Fatalf("unexpected %q in %q", s, tail)
			}
		}
	}
	assert([]string{c.dynamic, optional, "stable-value"}, nil)
	c.restart()
	c.dynamic = "dynamic-later"
	c.ask("two")
	assert([]string{c.dynamic}, []string{optional, "stable-value"})
	optional, warning = "", "finish-now"
	c.ask("three")
	assert([]string{"[optional] 已失效", warning}, []string{"stable-value", c.dynamic})
	c.ask("four")
	assert([]string{warning}, []string{"optional", "stable-value", c.dynamic})
	warning = ""
	r := c.ask("compact")
	assert([]string{"[limit] 已失效"}, []string{"stable-value", c.dynamic})
	rec, err := c.db.LookupThread(c.ctx, c.name, c.room)
	sqltest.Require(t, err)
	cp, items, _, err := c.db.Load(c.ctx, rec.Owner)
	sqltest.Require(t, err)
	if len(rec.Position.Fragments) != 0 || len(rec.Position.Seen) == 0 || cp.ToolCalls != 0 || r.usage != (llm.Usage{InputTokens: 100, CachedInputTokens: 20, OutputTokens: 9}) || rec.Position.Usage.InputTokens != 500 {
		t.Fatal(rec, cp.ToolCalls, r.usage)
	}
	for _, item := range items {
		if item.Event != nil && item.Event.Tool != "" {
			t.Fatal("compaction recorded as tool")
		}
	}
	c.restart()
	if next := c.ask("after"); next.id != first.id || !slices.Equal(next.sent, []string{"after"}) || next.usage.InputTokens != 100 {
		t.Fatal(next)
	}
	assert([]string{c.dynamic, "stable-value"}, []string{"finish-now", "optional"})
	c.ask("unchanged")
	assert(nil, []string{"["})
	for _, s := range c.specs {
		if s.System != c.base {
			t.Fatal("unstable system")
		}
	}
}

func TestConversationPreAckInterruption(t *testing.T) {
	c := newConversation(t, false)
	c.ask("initial")
	c.dynamic = "dynamic-retry"
	w := c.claim("interrupt-before-ack")
	if _, err := c.run(w); err == nil {
		t.Fatal("expected disconnect")
	}
	c.restart()
	out, err := c.run(w)
	sqltest.Require(t, err)
	sqltest.Require(t, c.db.Finish(c.ctx, w, out.Final[0].Text(), ""))
	if len(c.tails) != 3 || c.tails[1] != c.tails[2] || !strings.Contains(c.tails[2], c.dynamic) || c.specs[2].ThreadID != "" {
		t.Fatal(c.tails)
	}
}

func TestCompactionBeforeInterruptedTurn(t *testing.T) {
	c := newConversation(t, false)
	one := c.ask("one")
	w := c.claim("compact-stop")
	if _, err := c.run(w); err != external.Interrupted {
		t.Fatalf("expected interruption, got %v", err)
	}
	pos, err := c.db.LookupThread(c.ctx, c.name, c.room)
	sqltest.Require(t, err)
	if len(pos.Position.Fragments) != 0 || pos.Position.Usage.InputTokens != 170 || pos.Position.RunID != w.ID {
		t.Fatal(pos)
	}
	c.restart()
	out, err := c.run(w)
	sqltest.Require(t, err)
	if len(c.inputs[2]) != 0 || !strings.Contains(c.tails[2], c.dynamic) || c.specs[2].ThreadID != one.id || out.Usage.InputTokens != 200 {
		t.Fatal("lost fragments, replayed input or double-counted usage", c.tails, out.Usage)
	}
}

func TestStablePrefixThroughFinalization(t *testing.T) {
	c := newConversation(t, false)
	c.base = "fixed<!-- tools:read -->-available<!-- /tools -->"
	c.configure = func(a *agent.Agent) {
		a.Tools = []string{"read"}
		a.Registry = tool.NewRegistry()
		sqltest.Require(t, a.Registry.Register(tool.Definition{Tool: tool.Specification("read", nil), Version: "1", Handler: func(context.Context, tool.Action) (tool.Result, error) { return tool.Result{}, agent.ErrBudget }}))
		a.Budget.MaxAttempts = 4
		a.AddDynamic(agent.Fragment{ID: "clock"}, func(ctx context.Context, _ prompt.RenderInput) (string, error) {
			return fmt.Sprint("tick-", agent.Current(ctx).Cursor.Steps), nil
		})
		a.Output = &agent.OutputSpec{Final: &agent.FinalPolicy{
			Attempts: 2, Choice: llm.ToolChoice{Mode: "none"}, Prompts: []prompt.Block{{Body: "finish"}}, Repair: []prompt.Block{{Body: "repair"}},
			Project: func(context.Context, agent.Snapshot) ([]agent.Item, error) {
				return []agent.Item{agent.Text("user", "selected")}, nil
			},
		}, Validate: func(ctx context.Context, _ agent.Item) (agent.Validation, error) {
			switch agent.Current(ctx).Cursor.Steps {
			case 1:
				return agent.Validation{Hint: "check"}, nil
			case 2:
				return agent.Validation{Finalize: true}, nil
			case 3:
				return agent.Validation{Hint: "again"}, nil
			default:
				return agent.Validation{}, nil
			}
		}}
	}
	c.ask("one")
	if len(c.specs) != 2 || c.specs[0].System != "fixed-available" || c.specs[1].System != c.specs[0].System || c.specs[0].Tools.URL == "" || c.specs[1].Tools.URL != "" {
		t.Fatal("unexpected rebind or stale grant")
	}
	if len(c.tails) != 4 || !strings.Contains(c.tails[0], "tick-0") || !strings.Contains(c.tails[1], "tick-1") || strings.Contains(c.tails[1], c.dynamic) || !strings.Contains(c.tails[2], "finish") || !strings.Contains(c.tails[3], "repair") {
		t.Fatal(c.tails)
	}
}
