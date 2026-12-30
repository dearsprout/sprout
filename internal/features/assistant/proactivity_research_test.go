package assistant

import (
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	publicweb "github.com/dearsprout/sprout/internal/shared/publicweb"
	"strings"
	"testing"
	"time"
)

func TestProactivityPreparationAndSelectionShareResearchSnapshot(t *testing.T) {
	packet, proposal, selection, work := proactivePipelineFixture()

	source := currentPublicSourceFixture("science", "https://science.example.org/original", "Synthetic finding", packet.ObservedAt)
	packet.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: packet.ObservedAt, Sources: []proactivitydata.PublicSource{source}}}}
	proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
	proposal.Ideas[0].EvidenceSourceIDs = []string{source.ID}
	cp := observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: packet, ResearchStatus: "complete"}
	work.Resume, _ = fixtureValue(cp)
	store := &proactivePipelineStore{packet: packet, paired: true}
	stages := 0
	runtime := legacyProactivityRuntime(t, func(system, body string) string {
		stages++
		if strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())) || strings.HasPrefix(system, ideaJob.ProactiveIdeaPreparePrompt(t.Context())) {
			var got proactivitydata.Packet
			if json.Unmarshal([]byte(body), &got) != nil || proactivitydata.Digest(got.Research) != proactivitydata.Digest(proactivity.ModelPacket(packet).Research) || strings.Contains(body, `"page":`) {
				t.Fatal("preparer lost research")
			}
			return proactiveJSON(t, proposal)
		}
		if system == ideaJob.ProactiveDailySelectPrompt(context.Background()) {
			var got struct{ Packet proactivitydata.Packet }
			if json.Unmarshal([]byte(body), &got) != nil || proactivitydata.Digest(got.Packet.Research) != proactivitydata.Digest(proactivity.ModelPacket(packet).Research) || strings.Contains(body, `"page":`) {
				t.Fatal("selector lost research")
			}
			return proactiveJSON(t, selection)
		}
		t.Fatal("unexpected resumed stage")
		return `{}`
	})
	runtime.store = store
	if err := runPair(t, runtime, store, work); err != nil {
		t.Fatal(err)
	}
	if stages != 3 || store.finishCalls != 1 || store.packetCalls != 1 {
		t.Fatal("research resume reread private packet or did not finish")
	}
	work.ID += "-ideas"
	work.Kind = "ideas"
	work.Resume = fixtureResume(store.checkpoints[len(store.checkpoints)-1])
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if stages != 3 || store.outputApplications != 1 {
		t.Fatal("resume repeated model calls or publication")
	}
}

func currentPublicSourceFixture(topic, url, notes string, at time.Time) proactivitydata.PublicSource {
	p := publicweb.Page{Version: 1, URL: url, FinalURL: url, RetrievedAt: at, Status: "success", Complete: true, MediaType: "text/plain", Paragraphs: []publicweb.Paragraph{{Index: 1, Text: notes}}, ResponseBytes: len(notes), ResponseDigest: publicweb.Digest([]byte(notes))}
	p.Seal()
	return proactivity.NewPublicSource(topic, p, notes, at)
}

func TestProactivityRejectsHistoricalResearchWithinCurrentCheckpoint(t *testing.T) {
	for _, capability := range []bool{false, true} {
		p, _, _, w := proactivePipelineFixture()
		if capability {
			p.CapabilityResearch = &proactivitydata.CapabilityResearch{Version: 1, SessionID: p.SessionID, Status: "complete"}
		} else {
			p.Research = &proactivitydata.Research{Version: 1}
		}
		w.Resume = fixtureResume(json.RawMessage(proactiveJSON(t, observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: p})))
		s := &proactivePipelineStore{packet: p}
		r := readerContextRuntime(t, func(string, string) string { t.Fatal("old research triggered model"); return "{}" })
		r.store = s
		if err := r.Observer().Execute(t.Context(), w); err != nil || s.failure == "" || len(s.checkpoints) > 0 {
			t.Fatal("old research admitted", err)
		}
	}
}

type changedPublicStore struct {
	*proactivePipelineStore
	lost string
}

func (s *changedPublicStore) ValidateProactiveSources(_ context.Context, _ workdata.Work, p proactivitydata.Packet) error {
	if p.Research != nil {
		for _, topic := range p.Research.Topics {
			for _, source := range topic.Sources {
				if source.ID == s.lost {
					return proactivitydata.PublicChanges{s.lost: "public_changed"}
				}
			}
		}
	}
	return nil
}

func TestProactivityResumesAfterPublicSummaryWithoutStaleEvidence(t *testing.T) {
	p, proposal, selection, w := proactivePipelineFixture()
	lost := currentPublicSourceFixture("science", "https://science.example.org/a", "stale sentinel", p.ObservedAt)
	kept := currentPublicSourceFixture("science", "https://science.example.org/b", "current sentinel", p.ObservedAt)
	p.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: lost.QueryDigest, Status: "success", FinishedAt: p.ObservedAt, Sources: []proactivitydata.PublicSource{lost, kept}}}}
	cp := observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: p, ResearchStatus: "complete"}
	w.Resume, _ = fixtureValue(cp)
	proposal.Opportunities[0].EvidenceSourceIDs = []string{kept.ID}
	proposal.Opportunities[1].EvidenceSourceIDs = []string{lost.ID}
	proposal.Ideas = nil
	selection.IdeaKeys = nil
	store := &changedPublicStore{&proactivePipelineStore{packet: p}, lost.ID}
	stages := 0
	r := legacyProactivityRuntime(t, func(system, body string) string {
		stages++
		if strings.Contains(body, lost.ID) || strings.Contains(body, lost.Notes) || !strings.Contains(body, kept.ID) {
			t.Fatal("wrong public evidence")
		}
		if strings.HasPrefix(system, observer.ProactivePreparePrompt(t.Context())) {
			return proactiveJSON(t, proposal)
		}
		if strings.Contains(body, proposal.Opportunities[1].Key) {
			t.Fatal("stale dependent reached selection")
		}
		return proactiveJSON(t, selection)
	})
	r.store = store
	if err := r.execute(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if stages != 2 || store.outputApplications != 1 || len(store.finishedProposal.Opportunities) != 1 || store.finishedProposal.Opportunities[0].Key != selection.Keys[0] {
		t.Fatal(stages, store.failure)
	}
}
