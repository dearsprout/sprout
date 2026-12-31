package assistant

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/features/ideas"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"strings"
	"testing"
	"time"
)

type proactivePipelineStore struct {
	workStore
	packet              proactivitydata.Packet
	packetCalls         int
	paired              bool
	transferred         json.RawMessage
	checkpoints         []json.RawMessage
	checkpointErrorAt   int
	checkpointErrorWhen func(observer.ProactiveCheckpoint) bool
	finishCalls         int
	finishError         error
	finishedProposal    proactivitydata.Proposal
	finishedSelection   proactivitydata.Selection
	finishedWorkID      string
	outputApplications  int
}

func (s *proactivePipelineStore) ProactivePacket(context.Context, workdata.Work) (proactivitydata.Packet, error) {
	s.packetCalls++
	return s.packet, nil
}

func (s *proactivePipelineStore) SaveObservation(_ context.Context, _ workdata.Work, body json.RawMessage) error {
	var pending observer.ProactiveCheckpoint
	if err := json.Unmarshal(body, &pending); err != nil {
		return err
	}
	if s.checkpointErrorWhen != nil && s.checkpointErrorWhen(pending) {
		return errors.New("checkpoint phase write interrupted")
	}
	if s.checkpointErrorAt == len(s.checkpoints)+1 {
		return errors.New("checkpoint write interrupted")
	}
	s.checkpoints = append(s.checkpoints, append(json.RawMessage(nil), body...))
	return nil
}

func (s *proactivePipelineStore) FinishProactivity(_ context.Context, work workdata.Work, packet proactivitydata.Packet, proposal proactivitydata.Proposal, selection proactivitydata.Selection) error {
	s.finishCalls++
	if len(s.checkpoints) == 0 {
		return errors.New("finish attempted without durable preparation")
	}
	var checkpoint observer.ProactiveCheckpoint
	if err := json.Unmarshal(s.checkpoints[len(s.checkpoints)-1], &checkpoint); err != nil {
		return err
	}
	if checkpoint.Selection == nil || !sameCheckpointJSON(*checkpoint.Selection, selection) || !sameCheckpointJSON(*checkpoint.Proposal, proposal) || !sameCheckpointJSON(checkpoint.Packet, packet) {
		return errors.New("finish differs from durable selection")
	}
	s.finishedProposal, s.finishedSelection = proposal, selection
	if s.finishError != nil {
		return s.finishError
	}
	// Model the store's atomic, work-ID-idempotent finish boundary. The agent
	// must only retry this boundary, never reconstruct output or invoke tools.
	if s.finishedWorkID != work.ID {
		s.finishedWorkID = work.ID
		s.outputApplications++
	}
	return nil
}

func proactivePipelineFixture() (proactivitydata.Packet, proactivitydata.Proposal, proactivitydata.Selection, workdata.Work) {
	at := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	packet := proactivitydata.Packet{SessionID: "primary", Signature: "fixture-signature", ObservedAt: at,
		UserContext:   &proactivitydata.UserContext{Version: proactivitydata.Digest("memory fixture"), Memory: "Prefer concise useful outcomes. Never infer progress from silence."},
		Capabilities:  ideas.Capabilities(),
		LocalResearch: &proactivitydata.LocalResearch{Version: proactivitydata.LocalResearchVersion},
		Messages:      []proactivitydata.Message{{ID: "user-source", Role: "user", Text: "草稿已完成。我想比较周末方案。", At: at}, {ID: "assistant-source", Role: "assistant", Text: "这个方案已经完成。", At: at}},
		Goals:         []goalsdata.Goal{{ID: "goal-keep", Status: goalsdata.Active, Revision: 2}, {ID: "goal-drop", Status: goalsdata.Active, Revision: 3}},
		History:       []proactivitydata.Prior{{Key: "previous-pending", State: "pending", Text: "旧提议", At: at.Add(-time.Hour)}},
	}
	evidence := []proactivitydata.Citation{{MessageID: "user-source", Quote: "草稿已完成"}}
	proposal := proactivitydata.Proposal{
		Opportunities: []proactivitydata.Opportunity{{Key: "draft-next-step", Kind: "offer", Text: "可以把现有草稿整理成检查清单。", Reason: "用户明确完成草稿", Evidence: evidence, ExpiresAt: at.Add(time.Hour)},
			{Key: "less-useful", Kind: "heads_up", Text: "这里还有一个备选。", Reason: "候选待独立筛选", Evidence: evidence, ExpiresAt: at.Add(time.Hour)}},
	}
	deadline := at.Add(72 * time.Hour)
	for _, key := range []string{"idea-keep", "idea-drop"} {
		proposal.Ideas = append(proposal.Ideas, ideasdata.Proposal{Key: key, Detail: ideasdata.Detail{Summary: ideasdata.Summary{ExpiresAt: &deadline, Category: "生活规划", Title: "周末对比草稿", Summary: "可编辑的方案对比。", Kind: chatdata.SessionApp}, Preview: ideasdata.Preview{Title: "打开对比表", Description: "已准备的Markdown对比表。"}, Items: []ideasdata.Item{{ID: "comparison", Title: "对比表", Summary: "比较两种安排。", Selectable: true}}}, Sections: map[string]string{"comparison": "| 方案 | 特点 |\n| --- | --- |\n| 公园 | 户外 |"}, EvidenceMessageIDs: []string{"user-source"}})
	}
	selection := proactivitydata.Selection{Keys: []string{"draft-next-step"}, IdeaKeys: []string{"idea-keep"}, Reason: "只有这些成果现在值得保留"}
	work := workdata.Work{Submission: workdata.Submission{ID: "proactive-work", SessionID: packet.SessionID, Kind: proactivitydata.WorkKind, Model: "fixture"}, Work: job.Work[workdata.Resume]{Generation: 4}}
	return packet, proposal, selection, work
}

func proactiveJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (s *proactivePipelineStore) ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error {
	return nil
}
func (s *proactivePipelineStore) SearchProactiveLocal(_ context.Context, w workdata.Work, p proactivitydata.Packet, q proactivitydata.LocalQuery) (proactivitydata.LocalSearch, error) {
	return proactivitydata.LocalSearch{}, recorderr.ErrInvalid
}
func (s *proactivePipelineStore) LoadIdeaMaintenanceV2(context.Context, workdata.Work, proactivitydata.Packet, []proactivitydata.IdeaRetirement) (proactivitydata.IdeaMaintenanceAdmission, error) {
	return proactivitydata.IdeaMaintenanceAdmission{}, nil
}
func (s *proactivePipelineStore) CheckIdeaMaintenanceV2(_ context.Context, _ workdata.Work, _ proactivitydata.Packet, c []proactivitydata.IdeaMaintenanceCandidate, e []proactivitydata.IdeaMaintenanceExclusion, _ []proactivitydata.IdeaRetirement, _ string) (proactivitydata.IdeaMaintenanceAdmission, error) {
	return proactivitydata.IdeaMaintenanceAdmission{Candidates: c, Exclusions: e}, nil
}

func TestProactivityRejectsHistoricalAndIncompleteCheckpoints(t *testing.T) {
	for _, version := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 10} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			p, _, _, w := proactivePipelineFixture()
			s := &proactivePipelineStore{packet: p}
			r := readerContextRuntime(t, func(string, string) string { t.Fatal("rejected work invoked model"); return "{}" })
			r.store = s
			w.Resume = fixtureResume(json.RawMessage(proactiveJSON(t, observer.ProactiveCheckpoint{Version: version, Packet: p})))
			if err := r.Observer().Execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			if s.failure == "" || s.finishCalls != 0 || s.packetCalls != 0 || len(s.checkpoints) != 0 {
				t.Fatal("historical work resumed", s)
			}
		})
	}
	p, _, _, w := proactivePipelineFixture()
	for _, cp := range []observer.ProactiveCheckpoint{{Version: observer.CheckpointVersion, Packet: proactivitydata.Packet{SessionID: p.SessionID}}, {Version: observer.CheckpointVersion, Packet: p, Selection: &proactivitydata.Selection{}}, {Version: observer.CheckpointVersion, Packet: p, Proposal: &proactivitydata.Proposal{}}, {Version: observer.CheckpointVersion, Packet: p, LocalStage: "complete"}, {Version: observer.CheckpointVersion, Packet: p, Preparation: &observer.ProactivePreparationCheckpoint{Version: 1}}} {
		s := &proactivePipelineStore{packet: p}
		r := readerContextRuntime(t, func(string, string) string { t.Fatal("incomplete work invoked model"); return "{}" })
		r.store = s
		w.Resume = fixtureResume(json.RawMessage(proactiveJSON(t, cp)))
		if err := r.Observer().Execute(t.Context(), w); err != nil || s.failure == "" {
			t.Fatal("incomplete checkpoint resumed", err)
		}
	}
}

func TestProactivityCurrentPipelineResumesWithoutRepeatingPreparation(t *testing.T) {
	p, proposal, selection, w := proactivePipelineFixture()

	s := &proactivePipelineStore{packet: p, paired: true}
	calls := map[string]int{}
	r := legacyProactivityRuntime(t, func(system, body string) string {
		if strings.HasPrefix(system, ideaJob.ProactiveIdeaPreparePrompt(t.Context())) {
			calls["ideas"]++
			if !strings.Contains(body, "ideaIconNames") {
				t.Fatal("missing daily icons")
			}
			return proactiveJSON(t, proposal)
		}
		if strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())) {
			calls["prepare"]++
			return proactiveJSON(t, proposal)
		}
		if system == ideaJob.ProactiveDailySelectPrompt(context.Background()) {
			calls["select"]++
			return proactiveJSON(t, selection)
		}
		t.Fatalf("unexpected stage %s", system)
		return "{}"
	})
	r.store = s
	s.finishError = errors.New("commit unavailable")
	if err := runPair(t, r, s, w); !errors.Is(err, s.finishError) {
		t.Fatal(err, s.failure)
	}
	cp := latestProactiveCheckpoint(t, s)
	if cp.Version != observer.CheckpointVersion || cp.IdeaMaintenance == nil || cp.IdeaMaintenance.Version != 2 {
		t.Fatal("current stages missing", cp)
	}
	w.Kind = "ideas"
	w.Resume = fixtureResume(s.checkpoints[len(s.checkpoints)-1])
	s.finishError = nil
	if err := ideaJob.New(r.Observer()).Execute(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if calls["ideas"] != 1 || calls["prepare"] != 1 || calls["select"] != 1 || s.outputApplications != 1 {
		t.Fatal("resumed work repeated preparation", calls, s.outputApplications)
	}
}

func sameCheckpointJSON(a, b any) bool { return proactivitydata.Digest(a) == proactivitydata.Digest(b) }

func (s *proactivePipelineStore) ResolveProactiveSources(_ context.Context, w workdata.Work, p proactivitydata.Packet) (proactivitydata.Packet, error) {
	if w.SessionID != p.SessionID {
		return proactivitydata.Packet{}, recorderr.ErrInvalid
	}
	return p, nil
}

func TestProactivityRegularAndCatchupRunOnlyRequestedStages(t *testing.T) {
	for _, mode := range []string{"regular", "ideas-only"} {
		t.Run(mode, func(t *testing.T) {
			p, proposal, selection, w := proactivePipelineFixture()
			daily := mode == "ideas-only"
			if daily {
				w.Kind = "ideas"
				selection.Keys = nil
			} else {
				selection.IdeaKeys = nil
			}
			store := &proactivePipelineStore{packet: p}
			calls := 0
			runtime := legacyProactivityRuntime(t, func(system, body string) string {
				calls++
				prepare, selectPrompt := observer.ProactivePreparePrompt(t.Context()), observer.ProactiveSelectPrompt(t.Context())
				if daily {
					prepare, selectPrompt = ideaJob.ProactiveIdeaPreparePrompt(t.Context()), ideaJob.ProactiveDailySelectPrompt(t.Context())
				}
				if !daily && (strings.Contains(body, "ideaIconNames") || strings.Contains(body, "buildContract")) {
					t.Fatal("unexpected idea contract")
				}
				if strings.HasPrefix(system, prepare) {
					return proactiveJSON(t, proposal)
				}
				if system != selectPrompt {
					t.Fatal("unexpected stage", system)
				}
				return proactiveJSON(t, selection)
			})
			runtime.store = store
			if err := runtime.execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			cp := latestProactiveCheckpoint(t, store)
			if calls != 2 || store.outputApplications != 1 || (cp.Preparation != nil) == daily || (cp.IdeaPreparation != nil) != daily || (cp.IdeaReview != nil) != daily || (cp.IdeaMaintenance != nil) != daily || (len(store.finishedProposal.Ideas) > 0) != daily || (len(store.finishedProposal.Opportunities) > 0) == daily {
				t.Fatalf("unexpected stages or outputs: calls=%d, failure=%s", calls, store.failure)
			}
		})
	}
}

func (s *proactivePipelineStore) TransferOpportunities(_ context.Context, _ workdata.Work) (bool, error) {
	if !s.paired {
		return false, nil
	}
	s.transferred = s.checkpoints[len(s.checkpoints)-1]
	return true, nil
}
func (s *proactivePipelineStore) IdeaResearch(context.Context, workdata.Work) (json.RawMessage, bool, error) {
	return s.transferred, s.paired, nil
}
func (s *proactivePipelineStore) FinishIdeas(ctx context.Context, w workdata.Work, p proactivitydata.Packet, proposal proactivitydata.Proposal, selection proactivitydata.Selection) error {
	return s.FinishProactivity(ctx, w, p, proposal, selection)
}

func runPair(t *testing.T, r *Runtime, s *proactivePipelineStore, w workdata.Work) error {
	t.Helper()
	if err := r.execute(t.Context(), w); err != nil || len(s.transferred) == 0 {
		return err
	}
	w.ID, w.Kind, w.Resume = w.ID+"-ideas", "ideas", nil
	return r.execute(t.Context(), w)
}
