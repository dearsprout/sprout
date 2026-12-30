package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r22SealPage(t *testing.T, p publicwebcontract.Page) publicwebcontract.Page {
	t.Helper()
	p.Digest = ""
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	p.Digest = hex.EncodeToString(sum[:])
	if !p.Valid() {
		t.Fatal("invalid synthetic page")
	}
	return p
}

type r22Maintenance struct {
	maintenanceFixture
	pages     map[string]publicwebcontract.Page
	sources   []proactivitydata.PublicSource
	w         workdata.Work
	p         proactivitydata.Packet
	proposal  proactivitydata.Proposal
	selection proactivitydata.Selection
}

func r22MaintenanceFixture(t *testing.T, sameURL bool) r22Maintenance {
	return r22MaintenanceFixtureExpiry(t, sameURL, false)
}

func r22MaintenanceFixtureExpiry(t *testing.T, sameURL, expire bool) r22Maintenance {
	t.Helper()
	r19PrivateDatabase(t)
	f := newMaintenanceFixture(t, 0)
	w, p := f.packet(t)
	pages := map[string]publicwebcontract.Page{}
	sources := []proactivitydata.PublicSource{}
	proposal := proactivitydata.Proposal{}
	selection := proactivitydata.Selection{Reason: "Controlled original publication"}
	at := time.Now().UTC()
	for i := 0; i < 2; i++ {
		page := r20Page(t, fmt.Sprintf("Original source %d describes feature comparison.", i))
		page.URL = fmt.Sprintf("https://science.example.org/original-%d", i)
		page.FinalURL = page.URL
		page = r22SealPage(t, page)
		if sameURL && i == 1 {
			page = pages[sources[0].URL]
		}
		pages[page.URL] = page
		_, source := r20Public(t, page)
		if sameURL && i == 1 {
			source.Notes = "feature comparison"
		}
		source = proactivity.NewPublicSource("science", *source.Page, source.Notes, at)
		if expire && i == 0 {
			source.ExpiresAt = at.Add(1500 * time.Millisecond)
			source.ID = ""
			source.ID = "public:" + proactivitydata.Digest(source)
		}
		sources = append(sources, source)
		idea := sqltest.PersonalizedFixture()
		idea.Key = fmt.Sprintf("r22-card-%d", i)
		idea.EvidenceMessageIDs = []string{f.message}
		idea.EvidenceSourceIDs = []string{source.ID}
		idea = reviewedLegacyIdea(t, idea)
		proposal.Ideas = append(proposal.Ideas, idea)
		selection.IdeaKeys = append(selection.IdeaKeys, idea.Key)
		f.ids = append(f.ids, ideasstore.PersonalizedIdeaID(f.sid, idea.Key))
	}
	researchSources := sources

	p.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: at, Sources: researchSources}}}
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) { return pages[url], nil })
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proposal, selection))
	// A real new user observation, not a direct mutation of the maintenance card.
	sqltest.Require(t, proposal.FilterOutputs(selection))
	summary := "Price is checked; feature comparison remains."
	proactiveMessage(t, f.s, f.sid, summary, time.Now())
	var err error
	f.goal, err = f.s.UpdateGoal(f.ctx, f.sid, f.goal.ID, goalsdata.Change{Revision: f.goal.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
	sqltest.Require(t, err)
	f.other.Revision++
	w, p = f.packet(t)
	return r22Maintenance{f, pages, sources, w, p, proactivitydata.Proposal{RetireIdeas: []proactivitydata.IdeaRetirement{}}, proactivitydata.Selection{Reason: "Retain independent original promises"}}
}

func r22MaintenanceResults(cs []proactivitydata.IdeaMaintenanceCandidate) []proactivitydata.IdeaMaintenanceResult {
	out := []proactivitydata.IdeaMaintenanceResult{}
	for _, c := range cs {
		d := proactivitydata.IdeaMaintenanceDecision{IdeaID: c.IdeaID, ContractDigest: c.ContractDigest, Retain: true, Reason: "Original scope still applies", EvidenceGoalIDs: []string{c.ChangedGoals[0].ID}}
		for _, item := range c.Detail.Items {
			d.Items = append(d.Items, proactivitydata.IdeaMaintenanceItem{ID: item.ID, State: "unknown", Reason: "No evidence this original item completed"})
		}
		out = append(out, proactivitydata.IdeaMaintenanceResult{Decision: d, Review: proactivitydata.IdeaMaintenanceReview{IdeaID: c.IdeaID, Approve: true, Reason: "Independent review retains unchanged original scope"}})
	}
	return out
}

func (f *r22Maintenance) load(t *testing.T) proactivitydata.IdeaMaintenanceAdmission {
	t.Helper()
	a, err := f.s.LoadIdeaMaintenanceV2(f.ctx, f.w, f.p, f.proposal.RetireIdeas)
	sqltest.Require(t, err)
	if len(a.Candidates) != 2 {
		t.Fatalf("candidates=%d", len(a.Candidates))
	}
	return a
}

func (f *r22Maintenance) check(t *testing.T, a proactivitydata.IdeaMaintenanceAdmission, stage string) proactivitydata.IdeaMaintenanceAdmission {
	t.Helper()
	next, err := f.s.CheckIdeaMaintenanceV2(f.ctx, f.w, f.p, a.Candidates, a.Exclusions, f.proposal.RetireIdeas, stage)
	sqltest.Require(t, err)
	return next
}

func (f *r22Maintenance) finish(t *testing.T, a proactivitydata.IdeaMaintenanceAdmission) {
	t.Helper()
	f.p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: a.Candidates, Exclusions: a.Exclusions, Results: r22MaintenanceResults(a.Candidates), Retirements: f.proposal.RetireIdeas}
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, f.w, f.p, f.proposal, f.selection))
}

func TestR22MaintenancePublicIsolationAtEveryBoundary(t *testing.T) {
	for _, stage := range []string{"load", "decision", "review", "commit"} {
		for _, fault := range []string{"changed", "unavailable", "timeout", "all"} {
			t.Run(stage+"/"+fault, func(t *testing.T) {
				f := r22MaintenanceFixture(t, false)
				var mu sync.Mutex
				var probeMu sync.Mutex // Concurrent test probes must not acquire each other's advisory lock.
				failed := stage == "load"
				reads := map[string]int{}
				f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
					func() { probeMu.Lock(); defer probeMu.Unlock(); r20ReadUnlocked(t, f.s, ctx) }()
					mu.Lock()
					reads[url]++
					fail := failed && (url == f.sources[0].URL || fault == "all")
					mu.Unlock()
					if fail {
						switch fault {
						case "changed":
							p := f.pages[url]
							p.Title = "Corrected original"
							return r22SealPage(t, p), nil
						case "timeout":
							return publicwebcontract.Page{}, context.DeadlineExceeded
						default:
							return publicwebcontract.Page{}, errors.New("controlled unavailable")
						}
					}
					return f.pages[url], nil
				})
				var before []byte
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT json_group_array(json_object('id',idea_id,'detail',detail_json,'sections',sections_json,'public',public_sources_json) ORDER BY idea_id) FROM ideas`).Scan(&before))
				a := f.load(t)
				if stage != "load" {
					mu.Lock()
					failed = true
					mu.Unlock()
				}
				if stage != "commit" {
					a = f.check(t, a, stage)
					expected := 1
					if fault == "all" {
						expected = 2
					}
					if len(a.Exclusions) != expected {
						t.Fatalf("exclusions=%+v", a.Exclusions)
					}
					// Exclusion persists across a genuine DB close/reopen and source recovery.
					f.s.Close()
					var err error
					f.s, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
					sqltest.Require(t, err)
					defer f.s.Close()
					f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
						if url == f.sources[0].URL || fault == "all" {
							t.Error("excluded source was retried")
						}
						return f.pages[url], nil
					})
					a = f.check(t, a, "restore")
				}
				f.finish(t, a)
				var count int
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&count))
				expected := 1
				if fault == "all" {
					expected = 0
				}
				if count != expected {
					t.Fatalf("reconciliations=%d want%d", count, expected)
				}
				goal, err := f.s.Goal(f.ctx, f.sid, f.goal.ID)
				sqltest.Require(t, err)
				if goal.Revision != f.goal.Revision || goal.Summary != f.goal.Summary {
					t.Fatal("independent goal lost", goal)
				}
				var after []byte
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT json_group_array(json_object('id',idea_id,'detail',detail_json,'sections',sections_json,'public',public_sources_json) ORDER BY idea_id) FROM ideas`).Scan(&after))
				if string(after) != string(before) {
					t.Fatal("original card changed")
				}
				var final proactivitydata.Packet
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT packet_json FROM proactivity_checks WHERE session_id=?1`, f.sid).Scan(common.JsonInto(&final)))
				if final.IdeaMaintenance == nil || len(final.IdeaMaintenance.Exclusions) != 2-expected {
					t.Fatal("lost final exclusion evidence")
				}
				if err = f.s.FinishIdeas(f.ctx, f.w, f.p, f.proposal, f.selection); err == nil {
					t.Fatal("duplicate work re-applied", err)
				}
			})
		}
	}
}

func TestR22MaintenanceSharedURLAndProofExpiry(t *testing.T) {
	f := r22MaintenanceFixture(t, true)
	reads := 0
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		reads++
		r20ReadUnlocked(t, f.s, ctx)
		return f.pages[url], nil
	})
	a := f.load(t)
	if reads != 1 {
		t.Fatalf("same URL read %d times", reads)
	}
	fresh, excluded, err := f.s.FreshMaintenancePublicV2(f.ctx, f.sid, a.Candidates, nil, "commit")
	sqltest.Require(t, err)
	if len(excluded) > 0 {
		t.Fatal(excluded)
	}
	proofs := fresh.Value(proactivitydata.PublicResearchProofKey{}).(map[string]proactivitydata.PublicResearchProof)
	if len(proofs) != 2 {
		t.Fatal("distinct evidence did not get distinct bindings", len(proofs))
	}
	key := proactivitydata.PublicProofID(f.sid, f.sources[0])
	prior := proofs[key]
	delete(proofs, key)
	partial := proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: a.Candidates}
	sqltest.Require(t, f.s.Write(fresh, func(tx *common.Tx) error {
		return ideasstore.SettleMaintenanceProofs(fresh, tx, f.sid, &partial, "commit")
	}))
	if len(partial.Exclusions) != 1 || partial.Exclusions[0].IdeaID != f.ids[0] {
		t.Fatal("one source borrowed same-page evidence", partial.Exclusions)
	}
	proofs[key] = prior

	for key, proof := range proofs {
		proof.At = proof.At.Add(-31 * time.Second)
		proofs[key] = proof
	}
	b := proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: a.Candidates}
	sqltest.Require(t, f.s.Write(fresh, func(tx *common.Tx) error { return ideasstore.SettleMaintenanceProofs(fresh, tx, f.sid, &b, "commit") }))
	if len(b.Exclusions) != 2 || reads != 2 {
		t.Fatal("expired proof did HTTP in transaction or admitted card", reads, b.Exclusions)
	}
}

func TestR22MaintenanceGlobalFailuresRemainFatal(t *testing.T) {
	for _, mode := range []string{"lease_before", "lease_during", "session", "local_change", "parent_cancel", "shared_source", "source_binding"} {
		t.Run(mode, func(t *testing.T) {
			f := r22MaintenanceFixture(t, false)
			a := f.load(t)
			var reads atomic.Int64
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
				reads.Add(1)
				switch mode {
				case "lease_during":
					_, err := f.s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, f.w.ID)
					sqltest.Require(t, err)
				case "parent_cancel":
					cancel()
					return publicwebcontract.Page{}, ctx.Err()
				case "shared_source":
					return publicwebcontract.Page{}, errors.New("shared original unavailable")
				}
				return f.pages[url], nil
			})
			switch mode {
			case "lease_before":
				f.w.Generation++
			case "session":
				f.p.SessionID = recorderr.NewID()
			case "local_change":
				_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE messages SET body=body||' changed actual user fact' WHERE message_id=?1`, f.message)
				sqltest.Require(t, err)
			case "shared_source":
				f.p.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: "science", QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery("science")), Status: "success", FinishedAt: f.sources[0].RetrievedAt, Sources: f.sources[:1]}}}
			case "source_binding":
				a.Candidates[0].PublicSourcesDigest = proactivitydata.Digest("wrong immutable sources")
			}
			checked, err := f.s.CheckIdeaMaintenanceV2(ctx, f.w, f.p, a.Candidates, a.Exclusions, f.proposal.RetireIdeas, "review")
			if mode == "shared_source" {
				sqltest.Require(t, err)
				if len(checked.Exclusions) != len(a.Candidates) || reads.Load() != 2 {
					t.Fatal("unavailable pages must exclude their dependent cards")
				}
				return
			}
			if err == nil {
				t.Fatal("global failure isolated", mode)
			}
			if (mode == "lease_before" || mode == "session" || mode == "local_change" || mode == "source_binding") && reads.Load() != 0 {
				t.Fatal("invalid fixed scope reached network", reads.Load())
			}
		})
	}
}

// Expired but structurally authentic original evidence is a card-local reason,
// never a renewed public observation. No HTTP request is needed for that card.
func TestR22MaintenanceExpiredOriginalIsNotRenewed(t *testing.T) {
	f := r22MaintenanceFixtureExpiry(t, false, true)
	timer := time.NewTimer(time.Until(f.sources[0].ExpiresAt) + 10*time.Millisecond)
	defer timer.Stop()
	<-timer.C
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		if url == f.sources[0].URL {
			t.Fatal("expired original re-read")
		}
		return f.pages[url], nil
	})
	a := f.load(t)
	if len(a.Exclusions) != 1 || a.Exclusions[0].Reason != "public_expired" {
		t.Fatal(a.Exclusions)
	}
	f.finish(t, a)
}

func TestR22MaintenanceAuthorizationIsGlobal(t *testing.T) {
	r19PrivateDatabase(t)
	f := newConnectorPipelineFixture(t, true)
	f.allowed.Store(false)
	if _, err := f.s.LoadIdeaMaintenanceV2(f.ctx, f.work, f.packet, nil); !errors.Is(err, connectorcontract.ErrPermissionDenied) {
		t.Fatal("revoked connector softened", err)
	}
}

func TestR22MaintenanceSlowCardDoesNotConsumeFastCard(t *testing.T) {
	f := r22MaintenanceFixture(t, false)
	fast := make(chan struct{})
	slowStarted := make(chan struct{})
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		if url == f.sources[0].URL {
			close(slowStarted)
			<-ctx.Done()
			return publicwebcontract.Page{}, ctx.Err()
		}
		<-slowStarted
		close(fast)
		return f.pages[url], nil
	})
	started := time.Now()
	a := f.load(t)
	elapsed := time.Since(started)
	select {
	case <-fast:
	default:
		t.Fatal("fast card starved")
	}
	if len(a.Exclusions) != 1 || a.Exclusions[0].Reason != "public_timeout" || elapsed > 7*time.Second {
		t.Fatal("unbounded or batch-wide failure", elapsed, a.Exclusions)
	}
}

func TestR22MaintenanceFinalExclusionSurvivesCommitRollback(t *testing.T) {
	f := r22MaintenanceFixture(t, false)
	a := f.load(t)
	// Reject the final real write after its admission has been persisted. This
	// simulates a DB failure, without rewriting either model response or source.
	_, err := f.s.Pool.ExecContext(f.ctx, `CREATE TRIGGER r22_fail_apply BEFORE INSERT ON idea_reconciliations BEGIN SELECT RAISE(ABORT,'controlled final apply failure'); END`)
	sqltest.Require(t, err)
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		if url == f.sources[0].URL {
			return publicwebcontract.Page{}, errors.New("controlled unavailable")
		}
		return f.pages[url], nil
	})
	f.p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: a.Candidates, Results: r22MaintenanceResults(a.Candidates), Retirements: f.proposal.RetireIdeas}
	if err = f.s.FinishIdeas(f.ctx, f.w, f.p, f.proposal, f.selection); err == nil {
		t.Fatal("expected transaction failure")
	}
	var n int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&n))
	if n != 0 {
		t.Fatal("partial apply")
	}
	_, err = f.s.Pool.ExecContext(f.ctx, `DROP TRIGGER r22_fail_apply`)
	sqltest.Require(t, err)
	f.s.Close()
	f.s, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer f.s.Close()
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		if url == f.sources[0].URL {
			t.Error("same work re-admitted recovered card")
		}
		return f.pages[url], nil
	})
	a = f.check(t, a, "restore")
	if len(a.Exclusions) != 1 || a.Exclusions[0].Stage != "commit" {
		t.Fatal("lost durable commit exclusion", a.Exclusions)
	}
	f.finish(t, a)
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&n))
	if n != 1 {
		t.Fatal("bad reconciliation count", n)
	}
}

func TestR22MaintenanceLockTimeExpiryPersistedBeforeApply(t *testing.T) {
	f := r22MaintenanceFixture(t, false)
	a := f.load(t)
	fresh, excluded, err := f.s.FreshMaintenancePublicV2(f.ctx, f.sid, a.Candidates, nil, "commit")
	sqltest.Require(t, err)
	if len(excluded) != 0 {
		t.Fatal(excluded)
	}
	proofs := fresh.Value(proactivitydata.PublicResearchProofKey{}).(map[string]proactivitydata.PublicResearchProof)
	key := proactivitydata.PublicProofID(f.sid, f.sources[0])
	proof := proofs[key]
	proof.At = proof.At.Add(-31 * time.Second)
	proofs[key] = proof
	b := &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: a.Candidates, Results: r22MaintenanceResults(a.Candidates), Retirements: f.proposal.RetireIdeas}
	p := f.p
	p.IdeaMaintenance = b
	forced := errors.New("controlled failure during maintenance")
	passes := 0
	f.s.SetPublicReader(func(context.Context, string) (publicwebcontract.Page, error) {
		t.Error("network under apply/lock")
		return publicwebcontract.Page{}, errors.New("forbidden")
	})
	err = f.s.ApplyWithMaintenanceAdmission(fresh, f.w, b, func(tx *common.Tx) error {
		passes++
		if err := ideasstore.ValidateIdeaMaintenanceApply(fresh, tx, p, f.proposal); err != nil {
			return err
		}
		return forced
	})
	if !errors.Is(err, forced) || passes != 2 || len(b.Exclusions) != 1 {
		t.Fatal("did not persist/reenter before writes", err, passes, b.Exclusions)
	}
	g, err := f.s.Goal(f.ctx, f.sid, f.goal.ID)
	sqltest.Require(t, err)
	if g.Revision != f.goal.Revision {
		t.Fatal("failed transaction committed goal")
	}
	f.s.Close()
	f.s, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer f.s.Close()
	f.s.SetPublicReader(func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		if url == f.sources[0].URL {
			t.Error("expired proof was re-admitted after rollback")
		}
		return f.pages[url], nil
	})
	a = f.check(t, a, "restore")
	if len(a.Exclusions) != 1 || a.Exclusions[0].Reason != "public_unverified" {
		t.Fatal("lock-time exclusion lost", a.Exclusions)
	}
	f.finish(t, a)
}
