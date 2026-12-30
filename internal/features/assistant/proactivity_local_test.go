package assistant

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"strings"
	"testing"
	"time"
)

type localResearchStore struct {
	workStore
	searches, checks int
	changed          bool
	result           proactivitydata.LocalSearch
}

func (s *localResearchStore) ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error {
	s.checks++
	if s.changed {
		return recorderr.ErrConflict
	}
	return nil
}
func (s *localResearchStore) SearchProactiveLocal(_ context.Context, w workdata.Work, p proactivitydata.Packet, q proactivitydata.LocalQuery) (proactivitydata.LocalSearch, error) {
	s.searches++
	result := s.result
	result.Query = q
	return result, nil
}
func localResearchFixture() (workdata.Work, observer.ProactiveCheckpoint, *localResearchStore) {
	at := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	w := workdata.Work{Submission: workdata.Submission{ID: "local-work", SessionID: "local-session", Kind: proactivitydata.WorkKind}}
	p := proactivitydata.Packet{SessionID: w.SessionID, ObservedAt: at, Messages: []proactivitydata.Message{{ID: "recent", Role: "user", Text: "I finished the prices; the feature comparison remains.", At: at}}, Goals: []goalsdata.Goal{{ID: "comparison", Body: "Compare prices and features", Status: goalsdata.Active, Source: goalsdata.UserGoal, Revision: 2, UpdatedAt: &at}}, IdeaHistory: []proactivitydata.IdeaHistory{{Key: "comparison-card", Active: true, CreatedAt: at.Add(-time.Hour)}}}
	old := proactivitydata.Message{ID: "older", Role: "user", Text: "Compare the prices and the offline features of my two plans.", At: at.Add(-2 * time.Hour)}
	s := &localResearchStore{result: proactivitydata.LocalSearch{ReadAt: at, Sources: []proactivitydata.LocalSource{{ID: "message:older", Kind: "messages", SessionID: w.SessionID, Digest: strings.Repeat("a", 64), Message: &old}}}}
	return w, observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: p}, s
}
func localResearchReply(t *testing.T, system, body string) string {
	t.Helper()
	if strings.Contains(body, "connector-secret") || strings.Contains(body, "capability-secret") {
		t.Error("private source instructions crossed into user-owned research")
	}
	switch system {
	case observer.ProactiveLocalQueryPrompt(context.Background()):
		return `{"queries":[{"kind":"messages","text":"offline features"}]}`
	case observer.ProactiveLocalUserPrompt(context.Background()):
		if !strings.Contains(body, "message:older") {
			t.Error("earlier targeted evidence omitted")
		}
		return `{"findings":[{"sourceId":"message:recent","quote":"I finished the prices; the feature comparison remains.","summary":"Prices are done; features remain.","basis":"explicit","standing":"partial","remaining":"Feature comparison","ideaKey":"comparison-card"}]}`
	case observer.ProactiveLocalGoalPrompt(context.Background()):
		return `{"findings":[{"sourceId":"goal:comparison","quote":"Compare prices and features","summary":"Comparison remains active","basis":"explicit","standing":"ongoing"}]}`
	}
	t.Error("unexpected local research model stage")
	return `{}`
}

func TestLocalResearchCheckpointsResumeWithoutReselection(t *testing.T) {
	for _, stop := range []string{"selected", "after_search", "retrieved", "user_reported", "complete"} {
		t.Run(stop, func(t *testing.T) {
			work, cp, store := localResearchFixture()
			counts := map[string]int{}
			r := readerContextRuntime(t, func(system, body string) string { counts[system]++; return localResearchReply(t, system, body) })
			r.store = store
			var durable []byte
			interrupted := false
			save := func() error {
				var err error
				durable, err = json.Marshal(cp)
				if err != nil {
					return err
				}
				if !interrupted && (cp.LocalStage == stop || stop == "after_search" && cp.LocalStage == "selected" && len(cp.Packet.LocalResearch.Searches) == 1) {
					interrupted = true
					return context.Canceled
				}
				return nil
			}
			if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, save); !errors.Is(err, context.Canceled) {
				t.Fatalf("missing checkpoint interruption: %v", err)
			}
			var resumed observer.ProactiveCheckpoint
			if err := json.Unmarshal(durable, &resumed); err != nil {
				t.Fatal(err)
			}
			cp = resumed
			if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, save); err != nil {
				t.Fatal(err)
			}
			if cp.LocalStage != "complete" || len(cp.LocalReports.User) != 1 || len(cp.LocalReports.Goals) != 1 || store.searches != 1 {
				t.Fatalf("bad durable research: %+v reads=%d", cp, store.searches)
			}
			for _, prompt := range []string{observer.ProactiveLocalQueryPrompt(context.Background()), observer.ProactiveLocalUserPrompt(context.Background()), observer.ProactiveLocalGoalPrompt(context.Background())} {
				if counts[prompt] != 1 {
					t.Fatalf("repeated model phase %d", counts[prompt])
				}
			}
			if !cp.LocalReports.User[0].SourceAt.Equal(cp.Packet.ObservedAt) {
				t.Fatal("finding timestamp not pinned to source")
			}
			if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, save); err != nil {
				t.Fatal(err)
			}
			if store.searches != 1 {
				t.Fatal("complete research searched again")
			}
		})
	}
}

func TestLocalResearchChangedSourceStopsNextModel(t *testing.T) {
	for _, phase := range []string{"before_query", "after_query", "after_user_report"} {
		t.Run(phase, func(t *testing.T) {
			work, cp, store := localResearchFixture()
			calls := 0
			store.changed = phase == "before_query"
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				result := localResearchReply(t, system, body)
				if phase == "after_query" && system == observer.ProactiveLocalQueryPrompt(context.Background()) || phase == "after_user_report" && system == observer.ProactiveLocalUserPrompt(context.Background()) {
					store.changed = true
				}
				return result
			})
			r.store = store
			if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, func() error { return nil }); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("changed source accepted", err)
			}
			want := map[string]int{"before_query": 0, "after_query": 1, "after_user_report": 2}[phase]
			if calls != want {
				t.Fatalf("calls=%d want=%d", calls, want)
			}
		})
	}
}

func TestLocalResearchReportBindings(t *testing.T) {
	_, cp, _ := localResearchFixture()
	valid := observer.LocalFinding{SourceID: "message:recent", Quote: cp.Packet.Messages[0].Text, Summary: "Only features remain", Basis: "explicit", Standing: "partial", Remaining: "Features", IdeaKey: "comparison-card"}
	for _, tc := range []struct {
		name   string
		mutate func(*observer.LocalFinding)
	}{
		{"missing_source", func(f *observer.LocalFinding) { f.SourceID = "message:other-session" }},
		{"invented_quote", func(f *observer.LocalFinding) { f.Quote = "everything completed" }},
		{"partial_without_remaining", func(f *observer.LocalFinding) { f.Remaining = "" }},
		{"invented_card", func(f *observer.LocalFinding) { f.IdeaKey = "other-card" }},
		{"wrong_basis", func(f *observer.LocalFinding) { f.Basis = "authorized" }},
		{"wrong_status", func(f *observer.LocalFinding) { f.Standing = "retire" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := valid
			tc.mutate(&f)
			if observer.ValidateLocalFindings(cp.Packet, []observer.LocalFinding{f}, false, true) == nil {
				t.Fatal("forged finding accepted")
			}
		})
	}
	findings := []observer.LocalFinding{valid}
	if err := observer.ValidateLocalFindings(cp.Packet, findings, false, true); err != nil {
		t.Fatal(err)
	}
	findings[0].SourceAt = findings[0].SourceAt.Add(time.Second)
	if observer.ValidateLocalFindings(cp.Packet, findings, false, false) == nil {
		t.Fatal("tampered timestamp accepted")
	}
	cp.Packet.Messages[0].Role = "assistant"
	if observer.ValidateLocalFindings(cp.Packet, []observer.LocalFinding{valid}, false, true) == nil {
		t.Fatal("assistant quote accepted as user research")
	}
	cp.Packet.Messages[0].Role = "user"
	cp.Packet.Messages[0].At = cp.Packet.IdeaHistory[0].CreatedAt
	if observer.ValidateLocalFindings(cp.Packet, []observer.LocalFinding{valid}, false, true) == nil {
		t.Fatal("pre-authoring statement used for card state")
	}
	cp.Packet.UserContext = &proactivitydata.UserContext{Version: "v1", Memory: valid.Quote}
	valid.SourceID = "memory:v1"
	if observer.ValidateLocalFindings(cp.Packet, []observer.LocalFinding{valid}, false, true) == nil {
		t.Fatal("memory used as newer retirement evidence")
	}
}

func TestLocalResearchRejectsRepeatedAndInvalidQueries(t *testing.T) {
	for _, raw := range []string{
		`{"queries":[{"kind":"messages","text":"aa"},{"kind":"messages","text":"AA"}]}`,
		`{"queries":[{"kind":"messages","text":"a"}]}`,
		`{"queries":[{"kind":"web","text":"private phrase"}]}`,
		`{"queries":[{"kind":"messages","text":"aa"},{"kind":"goals","text":"bb"},{"kind":"progress","text":"cc"},{"kind":"messages","text":"dd"}]}`,
	} {
		work, cp, store := localResearchFixture()
		r := readerContextRuntime(t, func(string, string) string { return raw })
		r.store = store
		if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, func() error { return nil }); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatal("invalid local selection accepted", err)
		}
		if store.searches != 0 {
			t.Fatal("invalid query executed")
		}
	}
}
