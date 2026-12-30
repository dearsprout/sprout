package daily

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/features/proactivity"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type sourceCheck struct {
	observer.Store
	now     time.Time
	checked int
}

func (s *sourceCheck) ValidateProactiveSources(_ context.Context, _ workdata.Work, p data.Packet) error {
	s.checked++
	for _, topic := range p.Research.Topics {
		for _, src := range topic.Sources {
			if !src.Valid(s.now) {
				return data.PublicChanges{src.ID: "public_expired"}
			}
		}
	}
	return nil
}

func TestResearchReuseChecksExpiryAndSessionBeforeSaving(t *testing.T) {
	at := time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)
	const url = "https://science.example.org/test"
	page := publicweb.Page{Version: 1, URL: url, FinalURL: url, RetrievedAt: at, Status: "success", Complete: true, MediaType: "text/plain", Paragraphs: []publicweb.Paragraph{{Index: 1, Text: "fixture"}}, ResponseBytes: 7, ResponseDigest: publicweb.Digest([]byte("fixture"))}
	page.Seal()
	src := proactivity.NewPublicSource("science", page, "fixture", at)
	w := workdata.Work{Submission: workdata.Submission{Kind: "ideas", SessionID: "primary"}}
	p := data.Packet{SessionID: w.SessionID, ObservedAt: at, ResearchEpoch: 1, Signature: "fixture", LocalResearch: &data.LocalResearch{Version: data.LocalResearchVersion}}
	var prior observer.ProactiveCheckpoint
	if err := json.Unmarshal([]byte(`{"localReports":{"userFindings":[],"goalFindings":[]}}`), &prior); err != nil {
		t.Fatal(err)
	}
	prior.Version, prior.Packet, prior.LocalStage, prior.ResearchStatus = observer.CheckpointVersion, p, "complete", "complete"
	prior.Packet.CapabilityResearch = &data.CapabilityResearch{Version: data.CapabilityResearchVersion, SessionID: w.SessionID, Status: "complete"}
	prior.Packet.Research = &data.Research{Version: data.ResearchVersion, Topics: []data.ResearchTopic{{ID: "science", QueryDigest: src.QueryDigest, Status: "success", FinishedAt: at, Sources: []data.PublicSource{src}}}}
	prior.Preparation = &observer.ProactivePreparationCheckpoint{Version: 1, Raw: json.RawMessage("{}")}
	prior.Proposal = &data.Proposal{}
	if !prior.ValidDraft(w.SessionID) {
		t.Fatal("invalid fixture")
	}
	raw, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{src.ExpiresAt.Add(-time.Second), src.ExpiresAt} {
		s := &sourceCheck{now: now}
		svc := New(&observer.Service{Store: s})
		cp := Checkpoint{DailyVersion: 1}
		cp.Packet, cp.Version = p, observer.CheckpointVersion
		cp.Packet.ObservedAt = now
		saves := 0
		err := svc.restore(t.Context(), w, &cp, raw, false, func() error { saves++; return nil })
		if err != nil || saves != 1 || s.checked != 1 || !cp.valid(w.SessionID) || !cp.CompleteResearch() || !cp.Packet.ObservedAt.Equal(now) {
			t.Fatal("lost fresh admission or independent research", err, saves, s.checked)
		}
		if kept := len(cp.Packet.Research.Topics[0].Sources) > 0; kept != now.Before(src.ExpiresAt) {
			t.Fatal("public expiry", now, kept)
		}
	}
	s := &sourceCheck{now: at}
	svc := New(&observer.Service{Store: s})
	cp := Checkpoint{}
	cp.Packet = p
	w.SessionID = "other"
	if err := svc.restore(t.Context(), w, &cp, raw, true, func() error { t.Fatal("saved a foreign draft"); return nil }); !errors.Is(err, record.ErrConflict) || s.checked != 0 {
		t.Fatal("foreign session reached a source", err)
	}
}
