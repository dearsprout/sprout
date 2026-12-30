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
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r20Page(t *testing.T, text string) publicwebcontract.Page {
	t.Helper()
	p := publicwebcontract.Page{Version: 1, URL: "https://science.example.org/original", FinalURL: "https://science.example.org/original", RetrievedAt: time.Now().UTC().Add(-time.Second), Status: "success", Complete: true, Title: "Original synthetic report", MediaType: "text/html", Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: text}}, ResponseBytes: len(text)}
	sum := sha256.Sum256([]byte(text))
	p.ResponseDigest = hex.EncodeToString(sum[:])
	raw, _ := json.Marshal(p)
	sum = sha256.Sum256(raw)
	p.Digest = hex.EncodeToString(sum[:])
	if !p.Valid() {
		t.Fatal("invalid page fixture")
	}
	return p
}

func r20Public(t *testing.T, p publicwebcontract.Page) (*proactivitydata.Research, proactivitydata.PublicSource) {
	t.Helper()
	source := proactivity.NewPublicSource("science", p, p.Paragraphs[0].Text, time.Now().UTC())
	if !source.Valid(time.Now()) {
		t.Fatal("invalid source fixture")
	}
	return &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: source.RetrievedAt, Sources: []proactivitydata.PublicSource{source}}}}, source
}

func r20ReadUnlocked(t *testing.T, s *sqlite.Store, ctx context.Context) {
	t.Helper()
	check, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	writer, err := s.BeginTx(check, nil)
	if err != nil {
		t.Fatalf("page reader ran while database writer lock was held: %v", err)
	}
	sqltest.Require(t, writer.Rollback())
}

func TestR20PublicPublicationAndProofBinding(t *testing.T) {
	for _, mode := range []string{"unchanged", "changed", "unreadable", "lease_before", "lease_during", "wrong_session"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			page := r20Page(t, "Synthetic new discovery has an original passage.")
			var source proactivitydata.PublicSource
			p.Research, source = r20Public(t, page)
			proposal := proactiveOffer(p)
			proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
			calls := 0
			s.SetPublicReader(func(read context.Context, url string) (publicwebcontract.Page, error) {
				calls++
				r20ReadUnlocked(t, s, read)
				if url != page.URL {
					t.Fatal("unselected URL read")
				}
				if mode == "lease_during" {
					_, err := s.Pool.ExecContext(read, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
					sqltest.Require(t, err)
				}
				if mode == "changed" {
					return r20Page(t, "Changed original report retracts the discovery."), nil
				}
				if mode == "unreadable" {
					return publicwebcontract.Page{}, errors.New("controlled page unavailable")
				}
				return page, nil
			})
			if mode == "lease_before" {
				w.Generation++
			}
			if mode == "wrong_session" {
				p.SessionID = recorderr.NewID()
			}
			err := s.FinishProactivity(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "Original evidence reviewed"})
			if mode == "unchanged" || mode == "changed" || mode == "unreadable" {
				sqltest.Require(t, err)
			} else if err == nil {
				t.Fatal("invalid owner or lease accepted")
			}
			if (mode == "lease_before" || mode == "wrong_session") && calls != 0 {
				t.Fatal("invalid scope reached network")
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM proactivity_opportunities`).Scan(&count))
			if (mode == "unchanged") != (count == 1) {
				t.Fatalf("unexpected stored output %d", count)
			}
		})
	}
	s, ctx := sqltest.Database(t)
	page := r20Page(t, "Original evidence.")
	_, source := r20Public(t, page)
	s.SetPublicReader(func(context.Context, string) (publicwebcontract.Page, error) { return page, nil })
	fresh, err := s.FreshPublicResearch(ctx, "owner", []proactivitydata.PublicSource{source})
	sqltest.Require(t, err)
	if !proactivitydata.PublicResearchProven(fresh, "owner", []proactivitydata.PublicSource{source}) || proactivitydata.PublicResearchProven(fresh, "another", []proactivitydata.PublicSource{source}) || proactivitydata.PublicResearchProven(ctx, "owner", []proactivitydata.PublicSource{source}) {
		t.Fatal("proof scope/checkpoint isolation failed")
	}
	altered := source
	altered.Notes = "A different claim"
	if proactivitydata.PublicResearchProven(fresh, "owner", []proactivitydata.PublicSource{altered}) {
		t.Fatal("proof accepted altered source")
	}
	proofs := fresh.Value(proactivitydata.PublicResearchProofKey{}).(map[string]proactivitydata.PublicResearchProof)
	key := proactivitydata.PublicProofID("owner", source)
	expired := proofs[key]
	expired.At = time.Now().Add(-31 * time.Second)
	proofs[key] = expired
	if proactivitydata.PublicResearchProven(fresh, "owner", []proactivitydata.PublicSource{source}) {
		t.Fatal("expired proof accepted")
	}
}

func TestR20PublicIdeaRecheckAndReceipt(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	page := r20Page(t, "Synthetic useful original finding.")
	research, source := r20Public(t, page)
	calls := 0
	changed := false
	unavailable := false
	s.SetPublicReader(func(read context.Context, _ string) (publicwebcontract.Page, error) {
		calls++
		r20ReadUnlocked(t, s, read)
		if unavailable {
			return publicwebcontract.Page{}, errors.New("controlled outage")
		}
		if changed {
			return r20Page(t, "The source was corrected."), nil
		}
		return page, nil
	})
	proposal := sqltest.PersonalizedFixture()
	proposal.EvidenceSourceIDs = []string{source.ID}
	fresh, err := s.FreshPublicResearch(ctx, owner.ID, []proactivitydata.PublicSource{source})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(fresh, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(fresh, tx, owner.ID, []ideasdata.Proposal{proposal}, time.Now(), research)
	}))
	id := ideasstore.PersonalizedIdeaID(owner.ID, proposal.Key)
	_, err = s.IdeaDetail(ctx, id)
	sqltest.Require(t, err)
	request := ideasdata.ExecuteInput{SessionID: owner.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	receipt, err := s.ExecuteIdea(ctx, id, request)
	sqltest.Require(t, err)
	for _, mode := range []string{"changed", "unavailable"} {
		changed = mode == "changed"
		unavailable = mode == "unavailable"
		_, err = s.IdeaDetail(ctx, id)
		if !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("stale detail exposed", err)
		}
		catalog, err := s.IdeaCatalog(ctx)
		sqltest.Require(t, err)
		if len(catalog) != 1 {
			t.Fatal("stale card cataloged")
		}
		next := request
		next.RequestID = recorderr.NewID()
		_, err = s.ExecuteIdea(ctx, id, next)
		if !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("stale card activated", err)
		}
		before := calls
		replayed, err := s.ExecuteIdea(ctx, id, request)
		sqltest.Require(t, err)
		if replayed.ID != receipt.ID || calls != before {
			t.Fatal("successful receipt blocked/re-read")
		}
	}
}

func TestR20PublicDeliveryRereadAndCheckpoint(t *testing.T) {
	for _, mode := range []string{"before_model", "after_model", "read_failure", "restart_changed", "restart_unchanged", "lease_during"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			page := r20Page(t, "Synthetic original finding for delivery.")
			var source proactivitydata.PublicSource
			p.Research, source = r20Public(t, page)
			changed := false
			fail := false
			reads := 0
			reviews := 0
			reader := func(read context.Context, _ string) (publicwebcontract.Page, error) {
				reads++
				r20ReadUnlocked(t, s, read)
				if fail {
					return publicwebcontract.Page{}, errors.New("controlled outage")
				}
				if changed {
					return r20Page(t, "Corrected original finding."), nil
				}
				return page, nil
			}
			s.SetPublicReader(reader)
			proposal := proactiveOffer(p)
			proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "verified"}))
			if mode == "before_model" {
				changed = true
			}
			if mode == "read_failure" {
				fail = true
			}
			if mode == "restart_changed" || mode == "restart_unchanged" {
				packet, _, err := s.ClaimProactiveDelivery(ctx, time.Now())
				sqltest.Require(t, err)
				raw, _ := json.Marshal(proactivitydata.DeliveryDecision{Send: true, Text: "Original verified result."})
				_, err = s.Pool.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET status='reviewed',decision_json=?2,lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE delivery_id=?1`, packet.Key, string(raw))
				sqltest.Require(t, err)
				reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
				sqltest.Require(t, err)
				defer reopened.Close()
				s = reopened
				s.SetPublicReader(reader)
				changed = mode == "restart_changed"
			}
			s.SetProactiveDeliveryReviewer(func(_ context.Context, packet proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				reviews++
				if mode == "after_model" {
					changed = true
				}
				if mode == "lease_during" {
					_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE delivery_id=?1`, packet.Key)
					sqltest.Require(t, err)
				}
				return proactivitydata.DeliveryDecision{Send: true, Text: "Verified original result."}, nil
			})
			err := s.DispatchProactiveDelivery(ctx, time.Now())
			if mode == "restart_unchanged" {
				sqltest.Require(t, err)
			} else if err == nil && mode != "lease_during" {
				t.Fatal("bad page accepted")
			}
			messages, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			want := 1
			if mode == "restart_unchanged" {
				want = 2
			}
			if len(messages) != want {
				t.Fatal("unexpected delivery", mode, len(messages))
			}
			if (mode == "before_model" || mode == "read_failure" || mode == "restart_changed" || mode == "restart_unchanged") && reviews != 0 {
				t.Fatal("invalid source or persisted decision reran model")
			}
			if mode == "restart_unchanged" {
				before := reads
				sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
				if reads != before {
					t.Fatal("delivered receipt reread")
				}
			}
		})
	}
}

func TestR20PublicModelBoundaryAndMaintenance(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	page := r20Page(t, "Original verified source.")
	p.Research, _ = r20Public(t, page)
	calls := 0
	s.SetPublicReader(func(read context.Context, _ string) (publicwebcontract.Page, error) {
		calls++
		r20ReadUnlocked(t, s, read)
		return r20Page(t, "Changed content."), nil
	})
	if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("model boundary trusted stale read", err)
	}
	before := calls
	bad := w
	bad.Generation++
	if err := s.ValidateProactiveSources(ctx, bad, p); !errors.Is(err, job.ErrLease) || calls != before {
		t.Fatal("invalid lease reached reader", err)
	}
}

func TestR20PublicMaintenanceCannotRebindChangedOriginal(t *testing.T) {
	f := newMaintenanceFixture(t, 0)
	w, p := f.packet(t)
	page := r20Page(t, "Original promise depends on this public finding.")
	research, source := r20Public(t, page)
	p.Research = research
	changed := false
	calls := 0
	f.s.SetPublicReader(func(read context.Context, _ string) (publicwebcontract.Page, error) {
		calls++
		r20ReadUnlocked(t, f.s, read)
		if changed {
			return r20Page(t, "Changed public finding invalidates the old promise."), nil
		}
		return page, nil
	})
	idea := sqltest.PersonalizedFixture()
	idea.EvidenceMessageIDs = []string{f.message}
	idea.EvidenceSourceIDs = []string{source.ID}
	idea = reviewedLegacyIdea(t, idea)
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}, proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "Reviewed original promise"}))
	summary := "Price already checked; feature comparison remains."
	_, err := f.s.UpdateGoal(f.ctx, f.sid, f.goal.ID, goalsdata.Change{Revision: f.goal.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
	sqltest.Require(t, err)
	f.other.Revision++
	w, p = f.packet(t)
	admission, err := f.s.LoadIdeaMaintenanceV2(f.ctx, w, p, nil)
	candidates := admission.Candidates
	sqltest.Require(t, err)
	if len(candidates) != 1 {
		t.Fatal("missing maintenance candidate", len(candidates))
	}
	changed = true
	checked, err := f.s.CheckIdeaMaintenanceV2(f.ctx, w, p, candidates, admission.Exclusions, nil, "restore")
	sqltest.Require(t, err)
	if len(checked.Exclusions) != 1 || checked.Exclusions[0].IdeaID != candidates[0].IdeaID {
		t.Fatal("changed public promise was not isolated", checked.Exclusions)
	}
	proposal := proactivitydata.Proposal{}
	selection := proactivitydata.Selection{Reason: "Exclude unavailable original source"}
	sqltest.Require(t, proposal.FilterOutputs(selection))
	p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: candidates, Exclusions: checked.Exclusions, Retirements: proposal.RetireIdeas}
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proposal, selection))
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&count))
	if count != 0 || calls < 3 {
		t.Fatal("maintenance failed to reread", count, calls)
	}
}

func TestR20DeliveryOwnMessageDoesNotConsumeNewUserFacts(t *testing.T) {
	for _, newFact := range []bool{false, true} {
		t.Run(map[bool]string{false: "only_own_delivery", true: "new_user_fact"}[newFact], func(t *testing.T) {
			s, ctx, w, _ := deliveryTurnFixture(t)
			if newFact {
				proactiveMessage(t, s, w.SessionID, "New user fact: the remaining plan requires offline support.", time.Now())
			}
			s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				return proactivitydata.DeliveryDecision{Send: true, Text: "The comparison is ready."}, nil
			})
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
			var before, after int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind=?1`, proactivitydata.WorkKind).Scan(&before))
			sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind=?1`, proactivitydata.WorkKind).Scan(&after))
			want := before
			if newFact {
				want++
			}
			if after != want {
				t.Fatalf("newFact=%v before=%d after=%d", newFact, before, after)
			}
		})
	}
}

func TestR20PublicCardReadRechecksOwnerAfterNetwork(t *testing.T) {
	for _, surface := range []string{"detail", "catalog"} {
		t.Run(surface, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			owner, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			page := r20Page(t, "An authored original finding.")
			research, source := r20Public(t, page)
			s.SetPublicReader(func(context.Context, string) (publicwebcontract.Page, error) { return page, nil })
			fresh, err := s.FreshPublicResearch(ctx, owner.ID, []proactivitydata.PublicSource{source})
			sqltest.Require(t, err)
			proposal := sqltest.PersonalizedFixture()
			proposal.EvidenceSourceIDs = []string{source.ID}
			sqltest.Require(t, s.Write(fresh, func(tx *common.Tx) error {
				return ideasstore.ApplyProactiveIdeas(fresh, tx, owner.ID, []ideasdata.Proposal{proposal}, time.Now(), research)
			}))
			s.SetPublicReader(func(read context.Context, _ string) (publicwebcontract.Page, error) {
				r20ReadUnlocked(t, s, read)
				_, err := s.Pool.ExecContext(read, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, owner.ID)
				sqltest.Require(t, err)
				return page, nil
			})
			if surface == "detail" {
				_, err = s.IdeaDetail(ctx, ideasstore.PersonalizedIdeaID(owner.ID, proposal.Key))
				if !errors.Is(err, recorderr.ErrNotFound) {
					t.Fatal("archived owner detail returned", err)
				}
			} else {
				list, err := s.IdeaCatalog(ctx)
				sqltest.Require(t, err)
				if len(list) != 1 {
					t.Fatal("archived owner catalog returned")
				}
			}
		})
	}
}

func TestR20PublicFinishReadsOnlySelectedEvidence(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	page := r20Page(t, "The selected original finding.")
	research, source := r20Public(t, page)
	otherPage := r20Page(t, "An unselected finding.")
	otherPage.URL = "https://science.example.org/unselected"
	otherPage.FinalURL = otherPage.URL
	otherPage.Digest = ""
	raw, _ := json.Marshal(otherPage)
	sum := sha256.Sum256(raw)
	otherPage.Digest = hex.EncodeToString(sum[:])
	other := proactivity.NewPublicSource("science", otherPage, otherPage.Paragraphs[0].Text, source.RetrievedAt)
	research.Topics[0].Sources = append(research.Topics[0].Sources, other)
	p.Research = research
	if !research.Valid() {
		t.Fatal("invalid multi-source fixture")
	}
	calls := 0
	s.SetPublicReader(func(read context.Context, url string) (publicwebcontract.Page, error) {
		calls++
		if url != page.URL {
			t.Fatal("unselected finding fetched at final commit")
		}
		r20ReadUnlocked(t, s, read)
		return page, nil
	})
	proposal := proactiveOffer(p)
	proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "Selected one finding"}))
	if calls != 1 {
		t.Fatal("unexpected page reads", calls)
	}
}

func TestPublicPageLossOnlyRemovesDependentOutputs(t *testing.T) {
	for _, mode := range []string{"changed", "failed", "expired", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			at := time.Now().UTC().Add(-time.Hour)
			s, ctx, w, p := proactiveFixtureAt(t, at)
			page := r20Page(t, "original")
			good := r20Page(t, "preserved")
			good.URL += "/other"
			good.FinalURL = good.URL
			good.Seal()
			page.RetrievedAt = at
			page.Seal()
			good.RetrievedAt = at
			good.Seal()
			lost := proactivity.NewPublicSource("science", page, "original", at)
			kept := proactivity.NewPublicSource("science", good, "preserved", at)
			if mode == "expired" {
				lost.ExpiresAt = at.Add(30 * time.Minute)
				lost.ID = ""
				lost.ID = "public:" + proactivitydata.Digest(lost)
			}
			p.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: lost.QueryDigest, Status: "success", FinishedAt: at, Sources: []proactivitydata.PublicSource{lost, kept}}}}
			s.SetPublicReader(func(_ context.Context, url string) (publicwebcontract.Page, error) {
				if url == good.URL {
					return good, nil
				}
				if mode == "expired" {
					t.Fatal("expired page fetched")
				}
				if mode == "failed" {
					return publicwebcontract.Page{}, errors.New("synthetic network failure")
				}
				if mode == "revoked" {
					sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
				}
				return r20Page(t, "changed"), nil
			})
			proposal, selection := round17SharedProposal(t, p)
			proposal.Ideas[0].EvidenceSourceIDs = []string{lost.ID, kept.ID}
			proposal.Opportunities[0].EvidenceSourceIDs = []string{kept.ID}
			w = claimDaily(t, s, w)
			sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, selection))
			var cards, offers int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM ideas),(SELECT count(*) FROM proactivity_opportunities WHERE status='pending' AND public_sources_json->0->>'id'=?1)`, kept.ID).Scan(&cards, &offers))
			if cards != 0 || offers != map[bool]int{true: 0, false: 1}[mode == "revoked"] {
				t.Fatal("wrong survivors", cards, offers)
			}
		})
	}
}
