package assistant

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"errors"

	"reflect"
	"strings"
	"testing"
	"time"
)

type isolatedMaintenanceStore struct {
	workStore
	candidates []proactivitydata.IdeaMaintenanceCandidate
	fail       bool
	hard       error
}

func (s *isolatedMaintenanceStore) LoadIdeaMaintenanceV2(context.Context, workdata.Work, proactivitydata.Packet, []proactivitydata.IdeaRetirement) (proactivitydata.IdeaMaintenanceAdmission, error) {
	return proactivitydata.IdeaMaintenanceAdmission{Candidates: s.candidates}, s.hard
}
func (s *isolatedMaintenanceStore) CheckIdeaMaintenanceV2(_ context.Context, _ workdata.Work, _ proactivitydata.Packet, c []proactivitydata.IdeaMaintenanceCandidate, e []proactivitydata.IdeaMaintenanceExclusion, _ []proactivitydata.IdeaRetirement, stage string) (proactivitydata.IdeaMaintenanceAdmission, error) {
	if s.fail && !proactivitydata.MaintenanceExcluded(e, c[0].IdeaID) {
		e = append(append([]proactivitydata.IdeaMaintenanceExclusion(nil), e...), proactivitydata.IdeaMaintenanceExclusion{IdeaID: c[0].IdeaID, CandidateDigest: proactivitydata.Digest(c[0]), SourcesDigest: c[0].PublicSourcesDigest, Reason: "public_changed", Stage: stage, ObservedAt: time.Now().UTC()})
	}
	return proactivitydata.IdeaMaintenanceAdmission{Candidates: c, Exclusions: e}, s.hard
}
func isolatedMaintenanceCandidates() []proactivitydata.IdeaMaintenanceCandidate {
	cp := maintenanceShapeFixture(2)
	for i := range cp.Candidates {
		c := &cp.Candidates[i]
		c.Detail.Items = []ideasdata.Item{{ID: "remaining", Title: "Feature comparison", Selectable: true}}
		c.ChangedGoals = []goalsdata.Goal{{ID: "goal", Revision: 2}}
		c.PublicSourcesDigest = proactivitydata.Digest("sources-" + c.IdeaID)
		c.ContractDigest = proactivitydata.Digest(struct {
			Detail   ideasdata.Detail
			Sections map[string]string
			Build    *ideasdata.BuildSpec
		}{c.Detail, c.Sections, c.Build})
	}
	return cp.Candidates
}
func TestR22MaintenanceSavedStagesDoNotReroll(t *testing.T) {
	for _, stage := range []string{"load", "input", "decision", "review", "complete"} {
		t.Run(stage, func(t *testing.T) {
			candidates := isolatedMaintenanceCandidates()
			s := &isolatedMaintenanceStore{candidates: candidates}
			calls := map[string]int{}
			r := readerContextRuntime(t, func(system, input string) string {
				if strings.HasPrefix(system, ideaJob.IdeaMaintenancePrompt(context.Background())) {
					calls["decision"]++
					var supplied struct {
						Candidates []ideaJob.MaintenanceProjection `json:"candidates"`
					}
					if json.Unmarshal([]byte(input), &supplied) != nil {
						t.Fatal("bad input")
					}
					ds := []proactivitydata.IdeaMaintenanceDecision{}
					for _, c := range supplied.Candidates {
						ds = append(ds, proactivitydata.IdeaMaintenanceDecision{IdeaID: c.IdeaID, ContractDigest: c.ContractDigest, Retain: true, Items: []proactivitydata.IdeaMaintenanceItem{{ID: "remaining", State: "remaining", Reason: "Feature comparison remains"}}, EvidenceGoalIDs: []string{"goal"}, Reason: "Preserve original scope"})
					}
					return proactiveJSON(t, map[string]any{"decisions": ds})
				}
				if strings.HasPrefix(system, ideaJob.IdeaMaintenanceReviewPrompt(context.Background())) {
					calls["review"]++
					var supplied struct {
						Input struct {
							Candidates []ideaJob.MaintenanceProjection `json:"candidates"`
						} `json:"input"`
					}
					if json.Unmarshal([]byte(input), &supplied) != nil {
						t.Fatal("bad review input")
					}
					rs := []proactivitydata.IdeaMaintenanceReview{}
					for _, c := range supplied.Input.Candidates {
						if s.fail && c.IdeaID == "a" {
							t.Fatal("excluded card leaked to review")
						}
						rs = append(rs, proactivitydata.IdeaMaintenanceReview{IdeaID: c.IdeaID, Approve: true, Reason: "Independent original scope review"})
					}
					return proactiveJSON(t, map[string]any{"reviews": rs})
				}
				t.Fatal("unexpected model")
				return ""
			})
			r.store = s
			p := proactivitydata.Packet{SessionID: "owner"}
			proposal := proactivitydata.Proposal{}
			selection := proactivitydata.Selection{Reason: "Controlled selection"}
			w := workdata.Work{Submission: workdata.Submission{SessionID: "owner", Model: "fixture"}}
			var cp *ideaJob.ProactiveIdeaMaintenanceCheckpoint
			var durable []byte
			interrupted := false
			save := func() error {
				durable, _ = json.Marshal(cp)
				at := "load"
				if cp.Done {
					at = "complete"
				} else if len(cp.Batches) > 0 {
					b := cp.Batches[0]
					at = "input"
					if b.DecisionDone {
						at = "decision"
					}
					if b.ReviewDone {
						at = "review"
					}
				}
				if at == stage && !interrupted {
					interrupted = true
					s.fail = true
					return errors.New("crash after durable save")
				}
				return nil
			}
			err := ideaJob.New(r.Observer()).PrepareProactiveIdeaMaintenance(t.Context(), w, &p, &proposal, &selection, &cp, save)
			if err == nil || !interrupted {
				t.Fatal("did not interrupt", err)
			}
			var saved ideaJob.ProactiveIdeaMaintenanceCheckpoint
			if err = json.Unmarshal(durable, &saved); err != nil {
				t.Fatal(err)
			}
			rawDecision, rawReview := "", ""
			if len(saved.Batches) > 0 {
				rawDecision = saved.Batches[0].DecisionText
				rawReview = saved.Batches[0].ReviewText
			}
			cp = &saved
			if err = ideaJob.New(r.Observer()).PrepareProactiveIdeaMaintenance(t.Context(), w, &p, &proposal, &selection, &cp, save); err != nil {
				t.Fatal(err)
			}
			if !cp.Done || len(cp.Exclusions) != 1 || cp.Cursor != 2 || !cp.ValidShape() {
				t.Fatalf("bad resume %+v", cp)
			}
			if calls["decision"] != 1 || calls["review"] != 1 {
				t.Fatal("rerolled", calls)
			}
			if rawDecision != "" && cp.Batches[0].DecisionText != rawDecision || rawReview != "" && cp.Batches[0].ReviewText != rawReview {
				t.Fatal("rewrote captured response")
			}
			// Recovery does not re-admit a source, expand inputs, or repeat observations.
			s.fail = false
			before := proactivitydata.Digest(cp.Results)
			oldCalls := map[string]int{"decision": calls["decision"], "review": calls["review"]}
			if err = ideaJob.New(r.Observer()).PrepareProactiveIdeaMaintenance(t.Context(), w, &p, &proposal, &selection, &cp, save); err != nil {
				t.Fatal(err)
			}
			if len(cp.Exclusions) != 1 || before != proactivitydata.Digest(cp.Results) || !reflect.DeepEqual(oldCalls, calls) {
				t.Fatal("recovered source reran observations")
			}
			s.hard = context.Canceled
			if err = ideaJob.New(r.Observer()).PrepareProactiveIdeaMaintenance(t.Context(), w, &p, &proposal, &selection, &cp, save); !errors.Is(err, context.Canceled) {
				t.Fatal("parent cancellation softened", err)
			}
		})
	}
}
