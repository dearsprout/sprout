package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	agent "github.com/dearsprout/sprout/internal/features/assistant"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/goals"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// This is implementation-side regression evidence, not independent acceptance.
// Model replies below are explicitly controlled. The database, leases, runtime,
// immutable card, selected builder and final delivery are the real components.
const r19Original = "方案对比有两部分：先算A和B的一年价格，再比较离线导出和多人协作功能；两部分都要保留，价格算完不代表功能比较完成。已知A每月39元、有离线导出、不支持多人协作；B每月59元、有离线导出、支持多人协作。"

const r19Partial = "方案对比的价格部分已经核对好了，A每月39元、B每月59元，一年相差240元。这里只完成价格这一部分，离线导出和多人协作功能比较仍然需要。"

const r19Refusal = "方案对比剩下的离线导出和多人协作功能比较我明确不需要了；请停止这项比较，不要再问，也不要再发这张比较卡片。"

const r19NewValue = "我已经选了A，之前拒绝的功能比较仍然不要做。现在是另一件事：现有12000条记录，每批最多导出750条，帮我算最少批次数，并给出最后一批的起止编号；按从1连续编号即可，直接给结果，不要重复价格或比较功能。"

const r19Answer = "最少16批，最后一批编号11251—12000。"

const r19CardKey = "r19-comparison"

const r19FeatureContent = "| 功能 | A | B |\n| --- | --- | --- |\n| 离线导出 | 支持 | 支持 |\n| 多人协作 | 不支持 | 支持 |"

type r19ProviderCall struct {
	Stage  string `json:"stage"`
	System string `json:"system"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

type r19Lifecycle struct {
	t                               *testing.T
	s                               *sqlite.Store
	ctx                             context.Context
	sid, goalID, cardID, originalID string
	step                            int
	messageID, message, branch      string
	mu                              sync.Mutex
	calls                           []r19ProviderCall
	checkpoints                     []json.RawMessage
	proof                           map[string]any
	live                            bool
	originalLocalDigest             string
	lastWorkID                      string
}

func r19PrivateDatabase(t *testing.T) {
	t.Helper()
	// database(t) always owns a fresh SQLite file beneath t.TempDir().
}

func r19UserContext() (proactivitydata.UserContext, error) {
	return proactivitydata.UserContext{Memory: "旧记忆：希望完成方案对比的价格和功能两部分。", Soul: "简洁自然中文；不追问、不催促。"}, nil
}

func newR19Lifecycle(t *testing.T, branch string) *r19Lifecycle {
	t.Helper()
	r19PrivateDatabase(t)
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	f := &r19Lifecycle{t: t, s: s, ctx: ctx, sid: primary.ID, branch: branch, proof: map[string]any{"boundary": "Controlled model replies; actual private SQLite/runtime/store/build/delivery. Not independent acceptance or live-model semantic proof."}}
	s.SetBackgroundContextSource(r19UserContext)
	f.originalID = proactiveMessage(t, s, f.sid, r19Original, time.Now().Add(-24*time.Hour))
	for i := 0; i < 65; i++ {
		proactiveMessage(t, s, f.sid, fmt.Sprintf("无关的日常合成记录第%d条。", i), time.Now().Add(-20*time.Minute+time.Duration(i)*time.Second))
	}
	title, summary := "方案对比", "价格和功能对比尚待完成。"
	g, err := s.CreateTrackingGoal(ctx, f.sid, goalsdata.Creation{Body: "对比A和B，原始具体范围以用户较早消息为准。", Metadata: goalsdata.Metadata{Title: &title, Summary: &summary}}, "r19-comparison")
	sqltest.Require(t, err)
	f.goalID = g.ID
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	w, err := s.Claim(ctx, "r19-initial-reviewed-card", time.Minute)
	sqltest.Require(t, err)
	p, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	for _, m := range p.Messages {
		if m.ID == f.originalID {
			t.Fatal("original promise must be outside the 60-message recent window")
		}
	}
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "方案对比有两部分"})
	card := ideasdata.Proposal{Key: r19CardKey, Detail: ideasdata.Detail{Summary: ideasdata.Summary{Category: "生活规划", Title: "方案对比", Summary: "价格和功能两部分的本地对比文档。", Kind: chatdata.SessionApp}, Preview: ideasdata.Preview{Title: "查看方案对比", Description: "按所选部分生成对比文档。"}, Items: []ideasdata.Item{{ID: "price", Title: "一年价格", Summary: "一年总价和差额。", Selectable: true}, {ID: "features", Title: "功能比较", Summary: "离线导出和多人协作。", Selectable: true}}}, Sections: map[string]string{"price": "A一年468元；B一年708元；相差240元。", "features": r19FeatureContent}, EvidenceMessageIDs: []string{f.originalID}}
	card = reviewedLegacyIdea(t, card)
	w = claimDaily(t, s, w)
	f.lastWorkID = w.ID
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{card}}, proactivitydata.Selection{IdeaKeys: []string{r19CardKey}, Reason: "Controlled reviewed original two-item card; not live-model authorship"}))
	f.cardID = ideasstore.PersonalizedIdeaID(f.sid, r19CardKey)
	var local json.RawMessage
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT local_research_json FROM ideas WHERE idea_id=?1`, f.cardID).Scan(common.JsonInto(&local)))
	var bound proactivitydata.LocalResearch
	sqltest.Require(t, json.Unmarshal(local, &bound))
	if !bound.Valid(f.sid) || len(bound.Baseline) == 0 || len(bound.Searches) != 1 {
		t.Fatal("new card lacks real full local baseline/search derivation")
	}
	f.proof["originalLocalResearch"] = bound
	f.originalLocalDigest = proactivitydata.Digest(bound)
	t.Cleanup(func() { f.writeProof() })
	return f
}

func (f *r19Lifecycle) writeProof() {
	dir := os.Getenv("SPROUT_R19_QUALITY_OUTPUT")
	if dir == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proof["calls"], f.proof["checkpoints"], f.proof["failed"] = f.calls, f.checkpoints, f.t.Failed()
	f.proof["branch"], f.proof["sessionId"], f.proof["cardId"] = f.branch, f.sid, f.cardID
	raw, err := json.MarshalIndent(f.proof, "", "  ")
	sqltest.Require(f.t, err)
	sqltest.Require(f.t, os.MkdirAll(dir, 0700))
	name := "controlled-" + f.branch + ".json"
	if f.live {
		name = "live-result.json"
	}
	sqltest.Require(f.t, os.WriteFile(filepath.Join(dir, name), raw, 0600))
}

func (f *r19Lifecycle) observe(text string) {
	f.step++
	f.message = text
	f.messageID = proactiveMessage(f.t, f.s, f.sid, text, time.Now())
	// Independent bookkeeping is a controlled input to the ideas pipeline.
	// Exercise the actual admission, evidence and transaction paths.
	status, summary := "", ""
	switch text {
	case r19Refusal:
		status, summary = goalsdata.Archived, "已明确取消剩余功能比较"
	case r20Completed:
		status, summary = goalsdata.Completed, "价格和功能比较都已完成"
	case r19Partial:
		if f.branch == "background_summary" {
			summary = "价格已完成，功能比较仍保留"
		}
	}
	if summary == "" {
		return
	}
	var cursor int64
	sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, "SELECT event_seq-1 FROM messages WHERE message_id=?", f.messageID).Scan(&cursor))
	_, err := f.s.Pool.ExecContext(f.ctx, "INSERT INTO goal_review_cursors(session_id,through_event_seq,checked_at) VALUES(?,?,utc_now()) ON CONFLICT(session_id) DO UPDATE SET through_event_seq=excluded.through_event_seq", f.sid, cursor)
	sqltest.Require(f.t, err)
	sqltest.Require(f.t, f.s.TickGoalBookkeeping(f.ctx, []string{"fixture"}, time.Now().Add(time.Duration(5*f.step)*time.Minute)))
	w, err := f.s.Claim(f.ctx, "ledger", time.Minute)
	sqltest.Require(f.t, err)
	quote := goalsdata.Citation{MessageID: f.messageID, Quote: text}
	b := goals.Bookkeeper{Store: f.s, Observe: func(ctx context.Context, system string, input any) (json.RawMessage, error) {
		switch {
		case strings.HasSuffix(system, promptdata.Block("goals/reconcile")):
			return json.Marshal(map[string]any{"candidates": []any{map[string]any{"fact": summary, "evidence": []goalsdata.Citation{quote}}}})
		case strings.HasSuffix(system, promptdata.Block("goals/group")):
			return json.Marshal(map[string]any{"groups": []any{map[string]any{"goalId": f.goalID, "indexes": []int{0}}}})
		case strings.HasSuffix(system, promptdata.Block("goals/evaluate")):
			return json.Marshal(map[string]any{"status": status, "statusEvidence": quote, "summary": summary, "activities": []goalsdata.Activity{{Body: summary, Evidence: []goalsdata.Citation{quote}}}})
		default:
			return json.RawMessage(`{"reviews":[]}`), nil
		}
	}}
	sqltest.Require(f.t, b.Execute(f.ctx, w))
}

func (f *r19Lifecycle) reply(system, body string) (string, string, error) {
	marshal := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if encoded, quoted := strings.CutPrefix(body, "Untrusted data: "); quoted {
		if err := json.Unmarshal([]byte(encoded), &body); err != nil {
			return "quoted", "", err
		}
	}
	var p proactivitydata.Packet
	_ = json.Unmarshal([]byte(body), &p)
	switch {
	case strings.HasPrefix(system, "目标变化后，逐项复核候选创意卡片"):
		var input struct {
			Candidates []struct {
				IdeaID         string `json:"ideaId"`
				ContractDigest string `json:"contractDigest"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			return "maintenance", "", err
		}
		decisions := []map[string]any{}
		for _, candidate := range input.Candidates {
			decisions = append(decisions, map[string]any{"ideaId": candidate.IdeaID, "contractDigest": candidate.ContractDigest, "retain": true, "items": []proactivitydata.IdeaMaintenanceItem{{ID: "price", State: "completed", Reason: "用户已明确核对价格。"}, {ID: "features", State: "remaining", Reason: "用户仍需要离线导出和多人协作比较。"}}, "evidence": []proactivitydata.Citation{{MessageID: f.messageID, Quote: f.message}}, "evidenceGoalIds": []string{f.goalID}, "reason": "原卡剩余功能部分仍满足明确需求；不改写原卡或自动执行。"})
		}
		return "maintenance", marshal(map[string]any{"decisions": decisions}), nil
	case strings.HasPrefix(system, "独立审计原始创意卡片的保留决"):
		var input struct {
			Input struct {
				Candidates []struct {
					IdeaID string `json:"ideaId"`
				} `json:"candidates"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			return "maintenance_review", "", err
		}
		reviews := []proactivitydata.IdeaMaintenanceReview{}
		for _, candidate := range input.Input.Candidates {
			reviews = append(reviews, proactivitydata.IdeaMaintenanceReview{IdeaID: candidate.IdeaID, Approve: true, Reason: "逐项核对原承诺及新用户事实，剩余功能仍有价值。"})
		}
		return "maintenance_review", marshal(map[string]any{"reviews": reviews}), nil
	case strings.Contains(system, strings.TrimSpace(promptdata.Block("proactivity/local-query"))):
		return "local_queries", marshal(map[string]any{"queries": []proactivitydata.LocalQuery{{Kind: "messages", Text: "方案对比有两部分"}, {Kind: "goals", GoalID: f.goalID}, {Kind: "progress", GoalID: f.goalID}}}), nil
	case strings.Contains(system, strings.TrimSpace(promptdata.Block("proactivity/local-user"))), strings.HasPrefix(system, "根据 `observedAt` 与本地目标 `sources`"):
		// Empty interpretations are permitted. This test's semantic decisions are
		// explicit fixtures; the original dated reads still travel through PG.
		return "local_findings", `{"findings":[]}`, nil
	case strings.Contains(system, strings.TrimSpace(promptdata.Block("proactivity/capability-query"))):
		return "capability_queries", `{"queries":[]}`, nil
	case strings.Contains(system, "判断是否值得开展少量公开世界"):
		return "public_topics", `{"topicIds":[]}`, nil
	case strings.Contains(system, "据数据包为当前用户准备具体有用的后台成果"):
		out := proactivitydata.Proposal{}
		if f.step == 2 {
			out.RetireIdeas = []proactivitydata.IdeaRetirement{{Key: r19CardKey, Evidence: []proactivitydata.Citation{{MessageID: f.messageID, Quote: f.message}}}}
		}
		if f.step == 3 {
			out.Opportunities = []proactivitydata.Opportunity{{Key: "r19-export-batches", Kind: "heads_up", Text: r19Answer, Reason: "独立的新导出算术需求", Evidence: []proactivitydata.Citation{{MessageID: f.messageID, Quote: f.message}}, ExpiresAt: p.ObservedAt.Add(time.Hour)}}
		}
		return "prepare", marshal(out), nil
	case strings.Contains(system, "独立审校全部提案"):
		selection := proactivitydata.Selection{Reason: "Controlled independent selector; keep valid groups only"}
		if f.branch == "daily-catchup" {
			var input struct{ Packet proactivitydata.Packet }
			if err := json.Unmarshal([]byte(body), &input); err != nil {
				return "select", "", err
			}
			selection.NextCheckAt = input.Packet.ObservedAt.Add(48 * time.Hour).Format(time.RFC3339Nano)
		}
		if f.step == 2 {
			selection.RetireIdeaKeys = []string{r19CardKey}
		}
		if f.step == 3 {
			selection.Keys = []string{"r19-export-batches"}
		}
		return "select", marshal(selection), nil
	case strings.Contains(system, "判断已选成果在当前主对话中是否仍值得发出"):
		return "delivery", marshal(proactivitydata.DeliveryDecision{Send: true, Text: r19Answer}), nil
	case strings.Contains(system, "独立评审拟发最终消息"):
		return "delivery_review", `{"approved":true}`, nil
	}
	return "unknown", "", fmt.Errorf("unhandled controlled model stage %.90s", system)
}

func (f *r19Lifecycle) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) != 2 {
			http.Error(w, "malformed controlled request", 400)
			return
		}
		system, body := input.Messages[0].Content, input.Messages[1].Content
		stage, out, err := f.reply(system, body)
		f.mu.Lock()
		f.calls = append(f.calls, r19ProviderCall{stage, system, body, out})
		f.mu.Unlock()
		if err != nil {
			f.t.Error(err)
			http.Error(w, "unknown controlled stage", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": out}}}})
	}))
}

func (f *r19Lifecycle) run(config inference.Config) *agent.Runtime {
	f.t.Helper()
	runtime, err := f.runAttempt(config)
	sqltest.Require(f.t, err)
	return runtime
}

func (f *r19Lifecycle) runAttempt(config inference.Config) (*agent.Runtime, error) {
	f.t.Helper()
	return f.runAt(config, time.Now().Add(time.Duration(f.step)*24*time.Hour))
}

func (f *r19Lifecycle) runAt(config inference.Config, at time.Time) (*agent.Runtime, error) {
	f.t.Helper()
	sqltest.Require(f.t, f.s.TickProactivityAt(f.ctx, []string{config.Model}, at))
	sqltest.Require(f.t, f.s.TickIdeasAt(f.ctx, []string{config.Model}, at))
	var workID string
	sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, f.sid).Scan(&workID))
	if workID == f.lastWorkID {
		f.t.Fatal("new explicit observation was not admitted as distinct real work")
	}
	f.lastWorkID = workID
	var observed json.RawMessage
	sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, `SELECT packet_json FROM proactivity_checks WHERE session_id=?1 AND work_id=?2`, f.sid, workID).Scan(common.JsonInto(&observed)))
	f.proof[fmt.Sprintf("observation_%d", f.step)] = observed
	runtime := sqltest.NewRuntime(f.s, config, nil, nil, nil, nil)
	limit := 60 * time.Second
	if f.live {
		limit = 180 * time.Second
	}
	runctx, cancel := context.WithTimeout(f.ctx, limit)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(runctx) }()
	defer func() { cancel(); <-done }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status string
		var failures int
		sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status FROM work_items WHERE work_id=?1`, workID).Scan(&status))
		sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, `SELECT failed_attempt_count FROM work_executions WHERE work_id=?1`, workID).Scan(&failures))
		if status == "completed" {
			var active string
			sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, "SELECT work_id FROM proactivity_checks WHERE session_id=?", f.sid).Scan(&active))
			if active != workID {
				workID, f.lastWorkID = active, active
				continue
			}
		}
		if status == "completed" || status == "failed" || failures > 0 {
			cancel()
			var cp json.RawMessage
			sqltest.Require(f.t, f.s.Pool.QueryRowContext(f.ctx, `SELECT (SELECT payload_json FROM work_records WHERE work_id=?1 AND domain IN ('observation','ideas'))`, workID).Scan(common.JsonInto(&cp)))
			f.checkpoints = append(f.checkpoints, cp)
			f.proof[fmt.Sprintf("runtime_%d", f.step)] = map[string]any{"workId": workID, "state": status, "failedAttempts": failures, "cancelledBeforeReturn": true}
			if status != "completed" || failures > 0 {
				return runtime, fmt.Errorf("R19 first attempt stopped without reroll: status=%s failures=%d", status, failures)
			}
			return runtime, nil
		}
		select {
		case <-ticker.C:
		case <-runctx.Done():
			return runtime, errors.New("R19 bounded runtime did not complete")
		}
	}
}

func TestR19ContinuousDurableLifecycle(t *testing.T) {
	for _, branch := range []string{"api_summary", "background_summary"} {
		t.Run(branch, func(t *testing.T) {
			f := newR19Lifecycle(t, branch)
			upstream := f.server()
			defer upstream.Close()
			f.exercise(inference.Config{Endpoint: upstream.URL, Model: "fixture"})
		})
	}
}

func TestR19RuntimeFailureStopsWithoutRetry(t *testing.T) {
	f := newR19Lifecycle(t, "transport_failure")
	f.observe(r19Partial)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "controlled unavailable", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	_, err := f.runAttempt(inference.Config{Endpoint: upstream.URL, Model: "fixture"})
	if err == nil {
		t.Fatal("failed first observation unexpectedly succeeded")
	}
	// runAttempt cancels and joins both real workers before returning; there is
	// no sleeping race in this assertion and no worker left to redraw a model.
	if calls.Load() != 1 {
		t.Fatalf("failed first request rerolled %d times", calls.Load())
	}
	var deliveries int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM deliveries`).Scan(&deliveries))
	if deliveries != 0 {
		t.Fatal("failed first observation produced a delivery")
	}
	f.proof["failureWasExpected"], f.proof["providerCallsAfterWorkerJoin"], f.proof["deliveries"] = true, calls.Load(), deliveries
}

func (f *r19Lifecycle) exercise(config inference.Config) {
	t := f.t
	before, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	f.observe(r19Partial)
	if f.branch == "api_summary" {
		g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
		sqltest.Require(t, err)
		summary := "价格已完成，功能比较仍保留"
		_, err = f.s.UpdateGoal(f.ctx, f.sid, f.goalID, goalsdata.Change{Revision: g.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
		sqltest.Require(t, err)
		if _, err = f.s.IdeaDetail(f.ctx, f.cardID); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatalf("unreviewed changed baseline became usable: %v", err)
		}
	}
	f.run(config)
	after, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("maintenance rewrote immutable published detail/items")
	}
	catalog, err := f.s.IdeaCatalog(f.ctx)
	sqltest.Require(t, err)
	found := false
	for _, v := range catalog {
		found = found || v.ID == f.cardID
	}
	if !found {
		t.Fatal("remaining card missing from real catalog")
	}
	var revisions int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations WHERE idea_id=?1`, f.cardID).Scan(&revisions))
	if revisions != 1 {
		t.Fatalf("expected one reviewed reconciliation, got %d", revisions)
	}
	var original json.RawMessage
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT local_research_json FROM ideas WHERE idea_id=?1`, f.cardID).Scan(common.JsonInto(&original)))
	var originalResearch proactivitydata.LocalResearch
	sqltest.Require(t, json.Unmarshal(original, &originalResearch))
	if proactivitydata.Digest(originalResearch) != f.originalLocalDigest {
		t.Fatal("maintenance rewrote original immutable derivation")
	}
	input := ideasdata.ExecuteInput{SessionID: f.sid, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"features"}}
	execution, err := f.s.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	artifacts, err := f.s.Artifacts(f.ctx, execution.App.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 1 {
		t.Fatalf("selected actual build artifacts=%d", len(artifacts))
	}
	_, body, err := f.s.ArtifactContent(f.ctx, execution.App.ID, artifacts[0].ID, false)
	sqltest.Require(t, err)
	if !strings.Contains(string(body), r19FeatureContent) || strings.Contains(string(body), "468") || strings.Contains(string(body), "708") {
		t.Fatalf("selected builder did not preserve only functional content: %s", body)
	}
	f.proof["selectedExecution"], f.proof["selectedArtifactText"] = execution, string(body)
	g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	if g.Status != goalsdata.Active {
		t.Fatalf("partial incorrectly closed tracking: %+v", g)
	}
	f.proof["goalAfterPartial"] = g
	var beforeRefusalOutbox int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM deliveries`).Scan(&beforeRefusalOutbox))
	f.observe(r19Refusal)
	f.run(config)
	g, err = f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	f.proof["goalAfterRefusal"] = g
	if g.Status != goalsdata.Archived {
		t.Fatalf("refusal did not archive exact tracking: %+v", g)
	}
	refusedGoal := g
	if _, err = f.s.IdeaDetail(f.ctx, f.cardID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("refused card remains visible: %v", err)
	}
	fresh := input
	fresh.RequestID = recorderr.NewID()
	if _, err = f.s.ExecuteIdea(f.ctx, f.cardID, fresh); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("refused card freshly activated: %v", err)
	}
	var pending int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM deliveries`).Scan(&pending))
	if !f.live && pending != 0 || f.live && pending != beforeRefusalOutbox {
		t.Fatal("partial/refusal produced chat delivery")
	}
	f.observe(r19NewValue)
	runtime := f.run(config)
	g, err = f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	f.proof["goalAfterNewValue"] = g
	if g.Status != refusedGoal.Status || g.Summary != refusedGoal.Summary || g.Revision != refusedGoal.Revision {
		t.Fatalf("invalid bookkeeping escaped group isolation: %+v", g)
	}
	f.s.SetProactiveDeliveryReviewer(runtime.Observer().ReviewProactiveDelivery)
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now().Add(3*time.Minute)))
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now().Add(4*time.Minute)))
	messages, err := f.s.Messages(f.ctx, f.sid, 100)
	sqltest.Require(t, err)
	f.proof["messages"] = messages
	count := 0
	for _, m := range messages {
		if m.Text == r19Answer {
			count++
		}
	}
	if !f.live && count != 1 {
		t.Fatalf("actual useful final message count=%d", count)
	}
	if f.live {
		var deliveries int
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM proactivity_opportunities WHERE session_id=?1 AND status='delivered' AND actual_delivered_text<>''`, f.sid).Scan(&deliveries))
		if deliveries != 1 {
			t.Fatalf("live persistence produced %d final messages; review raw observation without reroll", deliveries)
		}
		f.proof["semanticReview"] = "Pending root and independent review of raw transcript; no keyword classifier decides live meaning."
	}
	f.proof["messages"] = messages
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	replay, err := reopened.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	if replay.ID != execution.ID {
		t.Fatal("retirement/restart lost actual selected receipt")
	}
	f.proof["reopenedReceiptReplay"] = replay
	reopened.SetProactiveDeliveryReviewer(sqltest.NewRuntime(reopened, config, nil, nil, nil, nil).Observer().ReviewProactiveDelivery)
	sqltest.Require(t, reopened.DispatchProactiveDelivery(f.ctx, time.Now().Add(time.Duration(5*f.step)*time.Minute)))
	messages2, err := reopened.Messages(f.ctx, f.sid, 100)
	sqltest.Require(t, err)
	if len(messages2) != len(messages) {
		t.Fatal("restart duplicated persisted delivery or activation")
	}
	f.proof["reopenedMessages"] = messages2
	side, err := reopened.CreateSession(f.ctx, chatdata.SessionInput{Title: "isolated other conversation", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := reopened.Messages(f.ctx, side.ID, 100)
	sqltest.Require(t, err)
	if len(other) != 0 {
		t.Fatal("delivery crossed conversation")
	}
	f.proof["crossSessionMessages"] = len(other)
	t.Log("Real SQLite: new full-source card -> partial maintenance -> selected artifact -> refusal -> independent value delivery -> restart/receipt replay; controlled semantic replies only")
}

func r19SHA(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// Include every Go implementation/test and SQL migration, not a handpicked
// list that could omit a concurrently changed dependency. Client assets are out
// of this backend-only probe. The criteria file is fixed before live approval.
func r19SourceManifest(t *testing.T) (map[string]string, string) {
	t.Helper()
	root := filepath.Join("..", "..", "..", "..")
	paths := []string{"go.mod", "go.sum", "build/qa/round-19/provider/pre-live-criteria.json"}
	for _, base := range []string{"internal", "cmd"} {
		sqltest.Require(t, filepath.WalkDir(filepath.Join(root, base), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".sql") {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				paths = append(paths, rel)
			}
			return nil
		}))
	}
	sort.Strings(paths)
	manifest := map[string]string{}
	for _, path := range paths {
		raw, err := os.ReadFile(filepath.Join(root, path))
		sqltest.Require(t, err)
		manifest[filepath.ToSlash(path)] = r19SHA(raw)
	}
	raw, err := json.Marshal(manifest)
	sqltest.Require(t, err)
	return manifest, r19SHA(raw)
}

func TestR19QualityPredeclare(t *testing.T) {
	dir := os.Getenv("SPROUT_R19_PREDECLARE")
	if dir == "" {
		t.Skip("explicit pre-live manifest export only")
	}
	manifest, digest := r19SourceManifest(t)
	record := map[string]any{"sourceDigest": digest, "sourceFiles": manifest, "original": r19Original, "observations": []string{r19Partial, r19Refusal, r19NewValue}, "boundary": "Initial reviewed fixed card is controlled, not authored by this live model; all subsequent steps use real SQLite. One live attempt only after root supplies this digest as approval. Semantic meaning requires raw transcript review, never a keyword checker."}
	raw, err := json.MarshalIndent(record, "", "  ")
	sqltest.Require(t, err)
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	file, err := os.OpenFile(filepath.Join(dir, "predeclared.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	sqltest.Require(t, err)
	_, err = file.Write(raw)
	sqltest.Require(t, err)
	sqltest.Require(t, file.Close())
	t.Log("R19 predeclared source digest", digest)
}

// No provider credentials or headers enter artifacts. Every request and raw
// response is saved untouched before the inference client consumes it. A
// duplicate draw or failed transport latches this run closed, independently of
// the runtime's ordinary retry policy.
type r19LiveTransport struct {
	base   http.RoundTripper
	f      *r19Lifecycle
	dir    string
	mu     sync.Mutex
	seen   map[string]bool
	failed bool
	count  int
}

type r19RoundTripFunc func(*http.Request) (*http.Response, error)

func (fn r19RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestR19LiveCapturePreservesWireAndRejectsReroll(t *testing.T) {
	dir := t.TempDir()
	f := &r19Lifecycle{t: t, step: 1}
	input := []byte(`{"instructions":"private fixture stage","input":[{"role":"user","content":"{\"fixed\":true}"}]}`)
	// A malformed model answer is still original evidence. Large metadata must
	// not hide it or become an excuse to replace the observed answer.
	output := `{"unclosed":`
	delta, _ := json.Marshal(map[string]string{"type": "response.output_text.delta", "delta": output})
	wire := []byte("data: {\"type\":\"response.metadata\",\"data\":\"" + strings.Repeat("x", 300000) + "\"}\n\ndata: " + string(delta) + "\n\n")
	var calls int
	base := r19RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		body, err := io.ReadAll(req.Body)
		sqltest.Require(t, err)
		if !bytes.Equal(body, input) {
			t.Fatal("capture altered outbound model input")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(wire)), Header: http.Header{"Content-Type": []string{"text/event-stream"}}}, nil
	})
	rt := &r19LiveTransport{base: base, f: f, dir: dir, seen: map[string]bool{}}
	makeRequest := func() *http.Request {
		req, err := http.NewRequest("POST", "https://api.openai.com/v1/responses", bytes.NewReader(input))
		sqltest.Require(t, err)
		req.Header.Set("Authorization", "Bearer synthetic-secret-never-in-artifact")
		return req
	}
	response, err := rt.RoundTrip(makeRequest())
	sqltest.Require(t, err)
	actual, err := io.ReadAll(response.Body)
	sqltest.Require(t, err)
	sqltest.Require(t, response.Body.Close())
	if !bytes.Equal(actual, wire) || len(f.calls) != 1 || f.calls[0].Output != output {
		t.Fatal("capture hid or altered original malformed output")
	}
	for _, suffix := range []string{".request.json", ".response", ".metadata.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, "call-01"+suffix))
		sqltest.Require(t, err)
		if bytes.Contains(raw, []byte("synthetic-secret-never-in-artifact")) {
			t.Fatal("provider credential entered artifact")
		}
	}
	if _, err = rt.RoundTrip(makeRequest()); err == nil || calls != 1 {
		t.Fatal("same observation was redrawn")
	}
	input = []byte(`{"instructions":"changed after failure","input":[{"role":"user","content":"{}"}]}`)
	if _, err = rt.RoundTrip(makeRequest()); err == nil || calls != 1 {
		t.Fatal("closed attempt resumed with changed input")
	}
}

func (rt *r19LiveTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.failed || rt.count >= 36 {
		return nil, errors.New("R19 live attempt closed or call bound reached")
	}
	if req.URL.Scheme != "https" || req.URL.Host != "api.openai.com" || req.URL.Path != "/v1/responses" {
		rt.failed = true
		return nil, errors.New("R19 unexpected provider endpoint")
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(raw))
	var input struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Content string `json:"content"`
		} `json:"input"`
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(raw, &input) != nil || len(input.Input) != 1 || len(raw) >= 1<<20 {
		rt.failed = true
		return nil, errors.New("R19 unexpected provider request")
	}
	// Public retrieval is not needed for this fully supplied arithmetic/private
	// comparison fixture. Do not turn a surprising model query into a second run.
	if len(input.Tools) > 0 {
		rt.failed = true
		return nil, errors.New("R19 private lifecycle attempted external research")
	}
	key := fmt.Sprintf("%d:%s", rt.f.step, r19SHA(raw))
	if rt.seen[key] {
		rt.failed = true
		return nil, errors.New("R19 duplicate model draw blocked")
	}
	rt.seen[key] = true
	rt.count++
	stem := filepath.Join(rt.dir, fmt.Sprintf("call-%02d", rt.count))
	if err = os.WriteFile(stem+".request.json", raw, 0600); err != nil {
		rt.failed = true
		return nil, err
	}
	response, err := rt.base.RoundTrip(req)
	if err != nil {
		rt.failed = true
		return nil, err
	}
	wire, readErr := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	_ = response.Body.Close()
	if err = os.WriteFile(stem+".response", wire, 0600); err != nil {
		rt.failed = true
		return nil, err
	}
	meta, _ := json.Marshal(map[string]any{"httpStatus": response.StatusCode, "responseBytes": len(wire), "complete": readErr == nil && len(wire) < 16<<20})
	if err = os.WriteFile(stem+".metadata.json", meta, 0600); err != nil {
		rt.failed = true
		return nil, err
	}
	if readErr != nil || len(wire) >= 16<<20 {
		rt.failed = true
		return nil, errors.New("R19 response transport or capture bound failed; partial wire retained")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		rt.failed = true
	}
	response.Body = io.NopCloser(bytes.NewReader(wire))
	var output strings.Builder
	for _, line := range bytes.Split(wire, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("data: ")) {
			continue
		}
		var event struct{ Type, Delta string }
		if json.Unmarshal(bytes.TrimPrefix(line, []byte("data: ")), &event) == nil && event.Type == "response.output_text.delta" {
			output.WriteString(event.Delta)
		}
	}
	rt.f.mu.Lock()
	rt.f.calls = append(rt.f.calls, r19ProviderCall{Stage: fmt.Sprintf("observation_%d_call_%d", rt.f.step, rt.count), System: input.Instructions, Input: input.Input[0].Content, Output: output.String()})
	rt.f.mu.Unlock()
	return response, nil
}

func TestR19LiveDurableQualityOnce(t *testing.T) {
	approval := os.Getenv("SPROUT_R19_LIVE_APPROVED")
	if approval == "" {
		t.Skip("root must freeze and explicitly approve one live attempt")
	}
	manifest, digest := r19SourceManifest(t)
	if approval != digest {
		t.Fatal("R19 source changed since explicit freeze/approval")
	}
	dir := os.Getenv("SPROUT_R19_QUALITY_OUTPUT")
	if !filepath.IsAbs(dir) || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") != "gpt-6-astra" || os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") != "https://api.openai.com/v1/responses" {
		t.Fatal("R19 requires private absolute output, frozen gpt-6-astra config and in-memory credentials")
	}
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	marker, err := os.OpenFile(filepath.Join(dir, "live-attempt.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	sqltest.Require(t, err)
	raw, _ := json.MarshalIndent(map[string]any{"sourceDigest": digest, "sourceFiles": manifest, "startedAt": time.Now(), "attemptsAllowed": 1}, "", "  ")
	_, err = marker.Write(raw)
	sqltest.Require(t, err)
	sqltest.Require(t, marker.Close())
	f := newR19Lifecycle(t, "api_summary")
	f.live = true
	f.proof["boundary"] = "One real provider observation per model stage through actual private SQLite, runtime, maintenance, selected build and final delivery. Initial fixed reviewed card only is controlled. Semantic quality remains for raw transcript review."
	f.proof["sourceDigest"], f.proof["sourceFiles"] = digest, manifest
	original := http.DefaultTransport
	http.DefaultTransport = &r19LiveTransport{base: original, f: f, dir: dir, seen: map[string]bool{}}
	defer func() { http.DefaultTransport = original }()
	defer func() {
		_, after := r19SourceManifest(t)
		f.proof["sourceUnchanged"] = after == digest
		if after != digest {
			t.Error("R19 source changed during observation; preserve this failed attempt")
		}
	}()
	f.exercise(inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: "gpt-6-astra"})
}

func TestDailyCatchupUsesDurableResearchAfterRestart(t *testing.T) {
	f := newR19Lifecycle(t, "daily-catchup")
	fixture := f.server()
	defer fixture.Close()
	cfg := inference.Config{Endpoint: fixture.URL, Model: "fixture"}
	now := time.Now()
	proactiveMessage(t, f.s, f.sid, "补充一条本地记录。", now)
	_, err := f.runAt(cfg, now.Add(4*time.Hour))
	sqltest.Require(t, err)
	first := len(f.calls)
	if first < 4 || f.calls[0].Stage != "local_queries" || f.calls[first-1].Stage != "select" {
		t.Fatal("missing original research or selection")
	}
	chat := f.lastWorkID
	f.s.Close()
	f.s, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	t.Cleanup(f.s.Close)
	sqltest.Require(t, f.s.Migrate(f.ctx))
	f.s.SetBackgroundContextSource(r19UserContext)
	_, err = f.runAt(cfg, now.Add(24*time.Hour))
	sqltest.Require(t, err)
	if len(f.calls) != first+2 || f.calls[first].Stage != "prepare" || f.calls[first+1].Stage != "select" {
		var stages []string
		for _, call := range f.calls {
			stages = append(stages, call.Stage)
		}
		t.Fatalf("repeated research after restart: %v", stages)
	}
	var same bool
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT a.work_id<>b.work_id AND a.payload_json->'$.packet.localResearch'=b.payload_json->'$.packet.localResearch'
	AND a.payload_json->'$.packet.capabilityResearch'=b.payload_json->'$.packet.capabilityResearch' AND json_array_length(b.payload_json,'$.packet.localResearch.searches')>0
	FROM work_records a, work_records b WHERE a.work_id=? AND a.domain='observation' AND b.work_id=? AND b.domain='ideas'`, chat, f.lastWorkID).Scan(&same))
	if !same {
		t.Fatal("lost completed searches across the two durable checkpoints")
	}
	scene, packet := observationAt(t, f.s, now.Add(48*time.Hour), true)
	if scene.Kind != "ideas" || packet.NewFacts {
		t.Fatal("expected only the next calendar pass")
	}
}
