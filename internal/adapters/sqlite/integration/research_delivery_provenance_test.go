package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r12Research(at time.Time) (*proactivitydata.Research, proactivitydata.PublicSource) {
	text := "A synthetic original finding, not a real-world assertion."
	page := publicwebcontract.Page{Version: 1, URL: "https://science.example.org/original", FinalURL: "https://science.example.org/original", RetrievedAt: at, Status: "success", Complete: true, Title: "Controlled original", MediaType: "text/html", Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: text}}, ResponseBytes: len(text)}
	sum := sha256.Sum256([]byte(text))
	page.ResponseDigest = hex.EncodeToString(sum[:])
	raw, _ := json.Marshal(page)
	sum = sha256.Sum256(raw)
	page.Digest = hex.EncodeToString(sum[:])
	s := proactivity.NewPublicSource("science", page, text, at)
	return &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: at, Sources: []proactivitydata.PublicSource{s}}}}, s
}

func r12PublicReader(s *sqlite.Store, source proactivitydata.PublicSource) {
	s.SetPublicReader(func(context.Context, string) (publicwebcontract.Page, error) { return *source.Page, nil })
}

func TestR12ResearchPersistsAndInvalidatesBeforeDelivery(t *testing.T) {
	for _, change := range []string{"unchanged", "corrupt_source", "private_context"} {
		t.Run(change, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			var source proactivitydata.PublicSource
			p.Research, source = r12Research(time.Now().UTC())
			r12PublicReader(s, source)
			proposal := proactiveOffer(p)
			proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
			selection := proactivitydata.Selection{Keys: []string{proposal.Opportunities[0].Key}, Reason: "Useful cited finding"}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, selection))
			var saved []proactivitydata.PublicSource
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT public_sources_json FROM proactivity_opportunities WHERE work_id=?1`, w.ID).Scan(common.JsonInto(&saved)))
			if len(saved) != 1 || proactivitydata.Digest(saved[0]) != proactivitydata.Digest(source) {
				t.Fatal("lost immutable provenance")
			}
			if change == "corrupt_source" {
				_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_opportunities SET public_sources_json=json_set(public_sources_json,'$[0].queryVersion',json('0')) WHERE work_id=?1`, w.ID)
				sqltest.Require(t, err)
			}
			if change == "private_context" {
				proactiveMessage(t, s, w.SessionID, "I no longer want this.", time.Now())
			}
			reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer reopened.Close()
			r12PublicReader(reopened, source)
			reviews := 0
			reopened.SetProactiveDeliveryReviewer(func(_ context.Context, current proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				reviews++
				if change == "private_context" {
					if len(current.Context.Messages) != 2 || current.Context.Messages[1].Text != "I no longer want this." {
						t.Error("missing current cancellation")
					}
					return proactivitydata.DeliveryDecision{}, nil
				}
				return proactivitydata.DeliveryDecision{Send: true, Text: current.Draft}, nil
			})
			sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
			wantReviews := 1
			if change == "corrupt_source" {
				wantReviews = 0
			}
			if reviews != wantReviews {
				t.Fatalf("reviews=%d want=%d", reviews, wantReviews)
			}
			msgs, err := reopened.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			count := 0
			for _, m := range msgs {
				if m.Role == "assistant" {
					count++
				}
			}
			want := 0
			if change == "unchanged" {
				want = 1
			}
			if count != want {
				t.Fatalf("delivered=%d want=%d", count, want)
			}
		})
	}
}

func TestR12PublicIdeaSourcesPrivateImmutableAndExpiry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	var currentSource proactivitydata.PublicSource
	for _, expired := range []bool{false, true} {
		at := time.Now().UTC()
		if expired {
			at = at.Add(-24*time.Hour + 2*time.Second)
		}
		research, source := r12Research(at)
		if !expired {
			currentSource = source
		}
		r12PublicReader(s, source)
		p := sqltest.PersonalizedFixture()
		if expired {
			p.Key += "-expired"
		}
		p.EvidenceSourceIDs = []string{source.ID}
		p = reviewedLegacyIdea(t, p)
		fresh, err := s.FreshPublicResearch(ctx, primary.ID, []proactivitydata.PublicSource{source})
		sqltest.Require(t, err)
		sqltest.Require(t, s.Write(fresh, func(tx *common.Tx) error {
			return ideasstore.ApplyProactiveIdeas(fresh, tx, primary.ID, []ideasdata.Proposal{p}, at, research)
		}))
		id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
		var saved []proactivitydata.PublicSource
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT public_sources_json FROM ideas WHERE idea_id=?1`, id).Scan(common.JsonInto(&saved)))
		if len(saved) != 1 || proactivitydata.Digest(saved[0]) != proactivitydata.Digest(source) {
			t.Fatal("idea source missing")
		}
		if _, err := s.Pool.ExecContext(ctx, `UPDATE ideas SET public_sources_json='[]' WHERE idea_id=?1`, id); err == nil {
			t.Fatal("source was mutable")
		}
		if expired {
			time.Sleep(time.Until(source.ExpiresAt) + 20*time.Millisecond)
		}
		detail, err := s.IdeaDetail(ctx, id)
		if expired {
			if !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatal("expired detail visible", err)
			}
		} else {
			sqltest.Require(t, err)
			raw, _ := json.Marshal(detail)
			if string(raw) == "" {
				t.Fatal("missing detail")
			}
			var wire map[string]any
			sqltest.Require(t, json.Unmarshal(raw, &wire))
			if _, exists := wire["public_sources"]; exists {
				t.Fatal("private provenance leaked")
			}
		}
		_, err = s.ExecuteIdea(ctx, id, ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full})
		if expired {
			if !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatal("expired idea activated", err)
			}
		} else {
			sqltest.Require(t, err)
		}
	}
	list, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 2 {
		t.Fatal("expired card leaked into catalogue", len(list))
	}
	fresh, err := s.FreshPublicResearch(ctx, primary.ID, []proactivitydata.PublicSource{currentSource})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(fresh, func(tx *common.Tx) error {
		p, e := ideasstore.ProactivePacket(fresh, tx, primary.ID, time.Now())
		if e != nil {
			return e
		}
		if len(p.Ideas) != len(list) || len(p.IdeaHistory) != 2 {
			t.Fatal("research catalogue differs from visible catalogue")
		}
		for _, h := range p.IdeaHistory {
			if h.Key == sqltest.PersonalizedFixture().Key+"-expired" && (!h.Active || h.Available || h.UnavailableReason != "public_source_unavailable") {
				t.Fatal("expired history is not distinguished from a current card")
			}
		}
		return nil
	}))
}

func TestR12MetadataBoundToObservationWithoutAccountProbes(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	configured := false
	calls := 0
	s.SetResearchDefinitions(func(bool) []connectorcontract.ResearchDefinition {
		calls++
		return []connectorcontract.ResearchDefinition{{ID: "fixture", Registered: true, DriverConfigured: configured, Connection: "unknown", Access: connectorcontract.Unknown, Consent: "unknown"}}
	})
	var first proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		first, err = ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if err != nil {
			return err
		}
		second, e := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if first.Signature != second.Signature || calls != 1 {
			t.Fatal("metadata not stable within transaction")
		}
		return e
	}))
	configured = true
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		next, e := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if next.Signature == first.Signature || next.ConnectorDefinitions[0].Access != connectorcontract.Unknown {
			t.Fatal("configuration change or unknown grant lost")
		}
		return e
	}))
}
