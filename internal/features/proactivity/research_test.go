package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	publicweb "github.com/dearsprout/sprout/internal/shared/publicweb"
	"testing"
	"time"
)

func TestPublicSourcesBoundToContentQueryAndExpiry(t *testing.T) {
	at := time.Now().UTC()
	s := verifiedResearchSource("science", "https://science.example.org/paper", "A concrete attributed result", at)
	r := &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: at, Sources: []proactivitydata.PublicSource{s}}}}
	if !r.Valid() {
		t.Fatal("valid research rejected")
	}
	if _, err := r.Sources([]string{s.ID}, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{{"invented"}, {s.ID, s.ID}} {
		if _, err := r.Sources(ids, at); err == nil {
			t.Fatal("unbound evidence accepted")
		}
	}
	if _, err := r.Sources([]string{s.ID}, at.Add(24*time.Hour)); err == nil {
		t.Fatal("expired evidence accepted")
	}
	for _, mutate := range []func(*proactivitydata.PublicSource){func(s *proactivitydata.PublicSource) { s.Notes = "altered" }, func(s *proactivitydata.PublicSource) { s.QueryVersion++ }, func(s *proactivitydata.PublicSource) { s.QueryDigest = "wrong" }, func(s *proactivitydata.PublicSource) { s.TopicID = "books" }, func(s *proactivitydata.PublicSource) { s.URL = "http://localhost/x" }, func(s *proactivitydata.PublicSource) { s.ExpiresAt = s.ExpiresAt.Add(time.Hour) }} {
		copy := s
		mutate(&copy)
		if copy.Valid(at) {
			t.Fatal("mutated source accepted")
		}
	}
	for _, u := range []string{"http://localhost/x", "http://127.0.0.1/x", "https://10.1.1.1/a", "https://host.internal/a", "https://user:password@public.example.org/a", "https://host.local/a"} {
		if proactivitydata.PublicURL(u) != "" {
			t.Fatal("private citation accepted", u)
		}
	}
}

func TestPublicEvidenceCannotReplacePrivateGrounding(t *testing.T) {
	at := time.Now().UTC()
	s := verifiedResearchSource("science", "https://science.example.org/paper", "New public result", at)
	p := proactivitydata.Packet{ObservedAt: at, Research: &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: at, Sources: []proactivitydata.PublicSource{s}}}}}
	o := proactivitydata.Opportunity{Key: "finding", Kind: "heads_up", Text: "Useful finding", Reason: "Relevant", ExpiresAt: at.Add(time.Hour), EvidenceSourceIDs: []string{s.ID}}
	if p.Validate(proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{o}}) == nil {
		t.Fatal("public facts replaced user relevance")
	}
	p.Messages = []proactivitydata.Message{{ID: "u1", Role: "user", Text: "Research science"}}
	o.Evidence = []proactivitydata.Citation{{MessageID: "u1", Quote: "Research science"}}
	if err := p.Validate(proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{o}}); err != nil {
		t.Fatal(err)
	}
	future := at.Add(48 * time.Hour)
	o.NotBefore = &future
	o.ExpiresAt = future.Add(time.Hour)
	if p.Validate(proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{o}}) == nil {
		t.Fatal("scheduled opportunity outlives source")
	}
}

func verifiedResearchSource(topic, url, notes string, at time.Time) proactivitydata.PublicSource {
	p := publicweb.Page{Version: 1, URL: url, FinalURL: url, RetrievedAt: at, Status: "success", Complete: true, MediaType: "text/plain", Paragraphs: []publicweb.Paragraph{{Index: 1, Text: notes}}, ResponseBytes: len(notes), ResponseDigest: publicweb.Digest([]byte(notes))}
	p.Seal()
	return NewPublicSource(topic, p, notes, at)
}
func TestHistoricalResearchEvidenceRejected(t *testing.T) {
	at := time.Now()
	s := verifiedResearchSource("science", "https://science.example.org/paper", "Supported result", at)
	s.QueryVersion = 1
	s.Page = nil
	s.ContentDigest = proactivitydata.Digest([]string{s.URL, s.Notes})
	s.ID = ""
	s.ID = "public:" + proactivitydata.Digest(s)
	if s.Valid(at) || proactivitydata.SourcesCurrent([]proactivitydata.PublicSource{s}, at) {
		t.Fatal("snippet evidence accepted")
	}
	r := &proactivitydata.Research{Version: 1}
	if r.Valid() {
		t.Fatal("historical research version accepted")
	}
}
