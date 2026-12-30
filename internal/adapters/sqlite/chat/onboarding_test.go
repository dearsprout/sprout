package chat_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var onboardingModel = workdata.ModelRequest{Candidates: []string{"fixture-main"}}

func TestOnboardingRootAdmissionRecoveryAndNaming(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	before, err := s.Onboarding(ctx)
	sqltest.Require(t, err)
	if before.Phase != "not_started" {
		t.Fatal(before)
	}
	_, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, workdata.ModelRequest{}, false)
	if !errors.Is(err, workdata.ErrModelUnavailable) {
		t.Fatal(err)
	}
	before, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if before.Phase != "not_started" {
		t.Fatal("failed admission mutated state", before)
	}
	var wg sync.WaitGroup
	results := make(chan onboardingdata.Onboarding, 8)
	failures := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			o, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{Locale: "zh-CN", TimeZone: "Asia/Shanghai"}, onboardingModel, false)
			results <- o
			failures <- err
		})
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		sqltest.Require(t, err)
	}
	var id string
	for o := range results {
		if id == "" {
			id = o.WorkID
		}
		if o.WorkID != id || o.Phase != "welcome_pending" {
			t.Fatal(o)
		}
	}
	public, err := s.Work(ctx, p.ID)
	sqltest.Require(t, err)
	if len(public) != 1 || public[0].Text != "首次引导" {
		t.Fatal("internal input exposed", public)
	}
	messages, err := s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatal("invented user transcript", messages)
	}
	w, err := s.Claim(ctx, "first-process", time.Minute)
	sqltest.Require(t, err)
	if w.OnboardingPhase != "welcome" || w.Model != "fixture-main" {
		t.Fatal(w)
	}
	var agent, kind, taskKind string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT w.agent_id,a.kind,w.kind FROM work_items w JOIN agents a USING(agent_id) WHERE w.work_id=?1`, w.ID).Scan(&agent, &kind, &taskKind))
	if agent != "root:"+p.ID || kind != "root" || taskKind != "chat" {
		t.Fatal(agent, kind, taskKind)
	}
	_, err = s.SubmitWorkInput(ctx, p.ID, w.ID, recorderr.NewID(), "请先做我的任务")
	if !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("user input attached to internal turn", err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	recovered, err := reopened.Claim(ctx, "replacement", time.Minute)
	sqltest.Require(t, err)
	if recovered.ID != w.ID || recovered.OnboardingPhase != "welcome" {
		t.Fatal(recovered)
	}
	if err := s.FinishOnboarding(ctx, w, []string{"stale"}, nil); !errors.Is(err, job.ErrLease) {
		t.Fatal(err)
	}
	sqltest.Require(t, reopened.FinishOnboarding(ctx, recovered, []string{"你好，我能帮你把事情做成。", "想怎么称呼我？也可以稍后再取名。"}, nil))
	o, err := s.Onboarding(ctx)
	sqltest.Require(t, err)
	if o.Phase != "awaiting_name" {
		t.Fatal(o)
	}
	messages, err = s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[0].Role != "assistant" || messages[0].ID == messages[1].ID {
		t.Fatal(messages)
	}
	replay, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, workdata.ModelRequest{}, false)
	sqltest.Require(t, err)
	if replay.WorkID != w.ID {
		t.Fatal(replay)
	}
	_, err = s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "chat", Text: "叫你芽芽"})
	sqltest.Require(t, err)
	ordinary, err := s.Claim(ctx, "naming", time.Minute)
	sqltest.Require(t, err)
	guidance, err := s.OnboardingGuidance(ctx, ordinary)
	sqltest.Require(t, err)
	if guidance != promptdata.Block("session/onboarding-guidance") || !strings.Contains(guidance, "onboarding.update_identity") {
		t.Fatalf("unexpected naming guidance: %q", guidance)
	}
	overrideDir := filepath.Join(t.TempDir(), "prompts")
	sqltest.Require(t, prompt.Export(overrideDir, "session/onboarding-guidance"))
	sqltest.Require(t, os.WriteFile(filepath.Join(overrideDir, "session/onboarding-guidance.md"), []byte(guidance+"\nSNAPSHOT_OVERRIDE_GUIDANCE"), 0600))
	overriddenSnap, err := prompt.Apply(overrideDir)
	sqltest.Require(t, err)
	overriddenGuidance, err := s.OnboardingGuidance(prompt.WithSnapshot(ctx, overriddenSnap), ordinary)
	sqltest.Require(t, err)
	if !strings.Contains(overriddenGuidance, "SNAPSHOT_OVERRIDE_GUIDANCE") {
		t.Fatalf("naming guidance ignored work snapshot: %q", overriddenGuidance)
	}
	sqltest.Require(t, s.OnboardingNamed(ctx, ordinary))
	o, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if o.Phase != "completed" {
		t.Fatal(o)
	}
	sqltest.Require(t, s.Finish(ctx, ordinary, "好，我叫芽芽。", ""))
}

func TestOnboardingRetryAndExistingProtection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	o, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{Variant: "conversational", Locale: "en"}, onboardingModel, true)
	sqltest.Require(t, err)
	first := o.WorkID
	sqltest.Require(t, s.CancelWork(ctx, first))
	repeat, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, true)
	sqltest.Require(t, err)
	if repeat.WorkID != first || repeat.WorkState != "cancelled" {
		t.Fatal(repeat)
	}
	o, err = s.ChangeOnboarding(ctx, "retry", onboardingdata.OnboardingInput{WorkID: first}, onboardingModel, true)
	sqltest.Require(t, err)
	if o.WorkID == first {
		t.Fatal("not retried")
	}
	repeat, err = s.ChangeOnboarding(ctx, "retry", onboardingdata.OnboardingInput{WorkID: first}, onboardingModel, true)
	sqltest.Require(t, err)
	if repeat.WorkID != o.WorkID {
		t.Fatal("retry replay duplicated")
	}
	w, err := s.Claim(ctx, "finish", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, w, []string{"Hello, I'm Sprout. What would you like to do?"}, nil))
	o, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if o.Phase != "completed" {
		t.Fatal(o)
	}
	// A primary session can already have messages when onboarding first starts.
	_, err = s.Pool.ExecContext(ctx, `DELETE FROM onboarding_state`)
	sqltest.Require(t, err)
	o, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, workdata.ModelRequest{}, false)
	sqltest.Require(t, err)
	if o.Phase != "existing" || o.SessionID != p.ID || o.WorkID != "" {
		t.Fatal(o)
	}
}

func TestOnboardingChildHandoffRootDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, false)
	sqltest.Require(t, err)
	welcome, err := s.Claim(ctx, "welcome", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, welcome, []string{"Hello"}, nil))
	_, err = s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "chat", Text: "今天周几？"})
	sqltest.Require(t, err)
	chat, err := s.Claim(ctx, "ordinary", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, chat, "星期一。", ""))
	state, err := s.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.Phase != "completed" {
		t.Fatal(state)
	}
	if guide, err := s.OnboardingGuidance(ctx, chat); err != nil || guide != "" {
		t.Fatal(err, guide)
	}
	for _, sub := range []workdata.Submission{{SessionID: p.ID, Kind: onboardingdata.OnboardingTourWorkKind, Text: "fake"}, {SessionID: p.ID, Kind: "chat", Text: "fake", OnboardingPhase: "welcome"}} {
		if _, err := s.Submit(ctx, sub); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatal("public forged internal turn", err)
		}
	}
	worker, err := s.QueueOnboardingTour(ctx, "apps-intro", "You can organize useful results in apps.", onboardingModel)
	sqltest.Require(t, err)
	replay, err := s.QueueOnboardingTour(ctx, "apps-intro", "You can organize useful results in apps.", workdata.ModelRequest{})
	sqltest.Require(t, err)
	if replay.ID != worker.ID {
		t.Fatal("duplicate child")
	}
	if _, err := s.QueueOnboardingTour(ctx, "apps-intro", "changed promise", onboardingModel); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.WorkByID(ctx, p.ID, worker.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("child visible", err)
	}
	child, err := s.Claim(ctx, "prepare", time.Minute)
	sqltest.Require(t, err)
	var agent, kind, taskKind string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT w.agent_id,a.kind,w.kind FROM work_items w JOIN agents a USING(agent_id) WHERE w.work_id=?1`, child.ID).Scan(&agent, &kind, &taskKind))
	if agent == "root:"+p.ID || kind != "subagent" || taskKind != "onboarding_tour" {
		t.Fatal(agent, kind, taskKind)
	}
	if err := s.OnboardingNamed(ctx, child); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal(err)
	}
	sqltest.Require(t, s.HandoffOnboardingTour(ctx, child))
	if err := s.HandoffOnboardingTour(ctx, child); !errors.Is(err, job.ErrLease) {
		t.Fatal(err)
	}
	root, err := s.Claim(ctx, "deliver", time.Minute)
	sqltest.Require(t, err)
	if root.Kind != "chat" || root.OnboardingPhase != "tour_delivery" || root.ParentID != child.ID || root.Model != "fixture-main" {
		t.Fatal(root)
	}
	messages, err := s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 {
		t.Fatal("child spoke directly", messages)
	}
	sqltest.Require(t, s.SetSettings(ctx, p.ID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
	offer, err := chatdata.ParseQuickReplies([]byte(`["试试","下次吧"]`))
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, root, []string{"还有个建议。", "可以把有用的成果整理到应用里。"}, offer.Options))
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	messages, err = s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 {
		t.Fatal("ignored followups setting", messages)
	}
	sqltest.Require(t, s.SetSettings(ctx, p.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(2*time.Minute)))
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(3*time.Minute)))
	messages, err = s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 5 || messages[3].QuickReplies != nil || messages[4].QuickReplies == nil || messages[4].Text != "可以把有用的成果整理到应用里。" {
		t.Fatal("root delivery", messages)
	}
}

func TestOnboardingSetupDoesNotInterruptExistingConversation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{Variant: "ui_driven"}, workdata.ModelRequest{}, false)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "chat", Text: "先帮我查一下资料"})
	sqltest.Require(t, err)
	o, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, false)
	sqltest.Require(t, err)
	if o.Phase != "existing" || o.WorkID != "" {
		t.Fatal(o)
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items`).Scan(&n))
	if n != 1 {
		t.Fatal("queued an unwanted welcome", n)
	}
}

func TestOnboardingDeferredTourExpiresAfterNewUserMessage(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, true)
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "welcome", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, w, []string{"Hello"}, nil))
	_, err = s.QueueOnboardingTour(ctx, "intro", "Try a app.", onboardingModel)
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "prepare", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.HandoffOnboardingTour(ctx, w))
	w, err = s.Claim(ctx, "root", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, w, []string{"可以试试应用。"}, nil))
	_, err = s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "chat", Text: "先不用介绍了，帮我做这件事"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM deliveries WHERE delivery_id=?1`, "onboarding:"+w.ID).Scan(&status))
	if status != "expired" {
		t.Fatal(status)
	}
	messages, err := s.Messages(ctx, p.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 {
		t.Fatal("old lesson interrupted new task", messages)
	}
}

func TestOnboardingQuickReplyAndRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, false)
	sqltest.Require(t, err)
	welcome, err := s.Claim(ctx, "welcome", time.Minute)
	sqltest.Require(t, err)
	offer, err := chatdata.ParseQuickReplies([]byte(`["给你取个名字","打个招呼"]`))
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishOnboarding(ctx, welcome, []string{"你好", "想做点什么？"}, offer.Options))
	sqltest.Require(t, s.RecoverOnboarding(ctx))
	msgs, err := s.Messages(ctx, p.ID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[0].QuickReplies != nil || msgs[1].QuickReplies == nil {
		t.Fatal(msgs)
	}
	w, err := s.ChooseQuickReply(ctx, p.ID, msgs[1].ID, offer.Options[0].ID, "", onboardingModel)
	sqltest.Require(t, err)
	if !w.InteractiveChat() || w.Text != "给你取个名字" {
		t.Fatal(w)
	}
	state, err := s.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.Phase != "awaiting_name" {
		t.Fatal(state)
	}
	chat, err := s.Claim(ctx, "ordinary", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, chat, "你想叫我什么？", ""))
	state, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.Phase != "completed" {
		t.Fatal(state)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE onboarding_state SET status='awaiting_name'`)
	sqltest.Require(t, err)
	sqltest.Require(t, s.RecoverOnboarding(ctx))
	state, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.Phase != "completed" {
		t.Fatal(state)
	}
}

func TestRecoverCompletedOnboardingRetiresOutstandingTurn(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	state, err := s.ChangeOnboarding(ctx, "start", onboardingdata.OnboardingInput{}, onboardingModel, false)
	sqltest.Require(t, err)
	_, err = s.Claim(ctx, "interrupted", time.Minute)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE onboarding_state SET status='completed'`)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.onboardingPhase','obsolete') WHERE work_id=?`, state.WorkID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.RecoverOnboarding(ctx))
	sqltest.Require(t, s.RecoverOnboarding(ctx))
	w, err := s.WorkByID(ctx, state.SessionID, state.WorkID)
	sqltest.Require(t, err)
	state, err = s.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.WorkID != "" || state.Phase != "completed" || w.State != "cancelled" {
		t.Fatal(state, w.State)
	}
}
