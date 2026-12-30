package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/features/ideas/publication"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestR15SourceFreeEpochABARejectsApply(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
	sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, connectorcontract.ErrPermissionDenied) {
		t.Fatalf("old source-free epoch passed: %v", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactiveOffer(p), proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}))
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM proactivity_opportunities`).Scan(&n))
	if n != 0 {
		t.Fatal("old epoch applied output")
	}
}

func TestR15DroppedSourceDoesNotInvalidateLocalApplyOrDelivery(t *testing.T) {
	f := newResolutionFixture(t, false)
	f.s.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
	})
	p, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE connector_research_sources SET expires_at=(strftime('%Y-%m-%d %H:%M:%f',observed_at,'+0.001 second') || '000000+00:00')`)
	sqltest.Require(t, err)
	time.Sleep(5 * time.Millisecond)
	proposal := proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{{Key: "local-comparison", Kind: "offer", Text: "A prepared local comparison is ready.", Reason: "local user evidence", Evidence: []proactivitydata.Citation{{MessageID: f.messageID, Quote: "Prepare an editable comparison from my local notes."}}, ExpiresAt: time.Now().Add(time.Hour)}}}
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, p, proposal, proactivitydata.Selection{Keys: []string{"local-comparison"}, Reason: "local only"}))
	acceptLegacyDelivery(t, f.s)
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now()))
	var status string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status FROM proactivity_opportunities WHERE opportunity_id='local-comparison'`).Scan(&status))
	if status != "delivered" {
		t.Fatalf("excluded expired source invalidated local outcome: %s", status)
	}
}

func TestR15DeniedNewSourceDoesNotReevaluateOldLocalFacts(t *testing.T) {
	f := newResolutionFixture(t, false)
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, claimDaily(t, f.s, f.work), f.packet, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "already evaluated"}))
	page := f.page
	page.Cursor = "changed"
	page.Observations = []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"new but unavailable"}`)}}
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner))
	_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	w, err := f.s.Claim(f.ctx, "again", time.Minute)
	sqltest.Require(t, err)
	p, err := f.s.ProactivePacket(f.ctx, w)
	sqltest.Require(t, err)
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		if a.AccountID == f.job.AccountID {
			return a, connectorcontract.ErrPermissionDenied
		}
		return a, nil
	})
	p, err = f.s.ResolveProactiveSources(f.ctx, w, p)
	sqltest.Require(t, err)
	if p.ConnectorResolution == nil || !p.ConnectorResolution.NoNewFacts {
		t.Fatal("old evaluated local/surviving facts requested another model pass")
	}
}

func TestR15TransientSourceRetriesBeforeModelDecision(t *testing.T) {
	f := newResolutionFixture(t, false)
	var calls atomic.Int32
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		calls.Add(1)
		return a, connectorcontract.ErrUnavailable
	})
	for failures := 0; failures < 2; failures++ {
		w := f.work
		w.Failures = failures
		_, err := f.s.ResolveProactiveSources(f.ctx, w, f.packet)
		if !errors.Is(err, connectorcontract.ErrUnavailable) {
			t.Fatalf("attempt %d prematurely discarded transient facts: %v", failures, err)
		}
		p, e := f.s.ProactivePacket(f.ctx, w)
		sqltest.Require(t, e)
		if p.ConnectorResolution != nil {
			t.Fatal("retry wrote irreversible resolution")
		}
	}
	f.s.SetConnectorResearch(f.plans, allowResolutionSource)
	w := f.work
	w.Failures = 2
	p, err := f.s.ResolveProactiveSources(f.ctx, w, f.packet)
	sqltest.Require(t, err)
	if len(p.ConnectorSources) != 2 || p.ConnectorResolution.Unavailable != 0 {
		t.Fatal("recovered sources lost")
	}
	if calls.Load() != 4 {
		t.Fatalf("unexpected pre-recovery calls: %d", calls.Load())
	}
}

func TestR15LocalStorageFailureDoesNotBecomeUnavailableSource(t *testing.T) {
	f := newResolutionFixture(t, false)
	_, err := f.s.Pool.ExecContext(f.ctx, `ALTER TABLE connector_research_pointers RENAME TO temporarily_missing_latest`)
	sqltest.Require(t, err)
	_, err = f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	var storage *publication.ConnectorResearchStorageError
	if !errors.As(err, &storage) {
		t.Fatalf("database error not preserved: %v", err)
	}
	p, err := f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if p.ConnectorResolution != nil {
		t.Fatal("storage failure discarded sources")
	}
}

func TestR15DeliveredHistoryUsesVisibleTextAndNoPrivateReason(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	proposal := proactiveOffer(p)
	proposal.Opportunities[0].Reason = "PRIVATE_REASON_CANARY"
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}))
	acceptLegacyDelivery(t, s)
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	var packet proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var err error
		packet, err = ideasstore.ProactivePacket(ctx, tx, w.SessionID, time.Now())
		return err
	}))
	if len(packet.History) != 1 || packet.History[0].Key != "study:compare" || packet.History[0].Reason != "" {
		t.Fatalf("duplicate key or private reason: %+v", packet.History)
	}
	// The public API currently allows deleting user messages only. Simulate an
	// existing/imported tombstone to verify no alternate history bypass exists.
	_, err := s.Pool.ExecContext(ctx, `UPDATE messages SET deleted_at=utc_now() WHERE event_seq IN (SELECT event_seq FROM session_events WHERE session_id=?1) AND role='assistant'`, w.SessionID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var err error
		packet, err = ideasstore.ProactivePacket(ctx, tx, w.SessionID, time.Now())
		return err
	}))
	raw, err := json.Marshal(proactivity.ModelPacket(packet))
	sqltest.Require(t, err)
	if strings.Contains(string(raw), proposal.Opportunities[0].Text) || strings.Contains(string(raw), "PRIVATE_REASON_CANARY") {
		t.Fatal("deleted delivered history reintroduced model content")
	}
}

func TestR15CatalogMetadataAloneDoesNotAdmitObservation(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	s.SetResearchDefinitions(func(bool) []connectorcontract.ResearchDefinition { return []connectorcontract.ResearchDefinition{{}} })
	_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&n))
	if n != 1 {
		t.Fatalf("metadata made %d observations", n)
	}
}

func TestR15SlowFirstSourceLeavesBudgetForHealthySecond(t *testing.T) {
	f := newResolutionFixture(t, false)
	first := f.packet.ConnectorSources[0].Authorization.AccountID
	var healthy atomic.Int32
	f.s.SetConnectorResearch(f.plans, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		if a.AccountID == first {
			<-ctx.Done()
			return a, ctx.Err()
		}
		healthy.Add(1)
		return a, nil
	})
	// Third attempt permits a durable reduction; first-attempt retry is covered
	// independently above. The first provider may consume only its own share.
	f.work.Failures = 2
	start := time.Now()
	p, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	if healthy.Load() != 1 || len(p.ConnectorSources) != 1 || p.ConnectorSources[0].Authorization.AccountID == first || p.ConnectorResolution.Unavailable != 1 {
		t.Fatalf("slow source starved healthy one: healthy=%d resolution=%+v", healthy.Load(), p.ConnectorResolution)
	}
	if d := time.Since(start); d < 4*time.Second || d > 8*time.Second {
		t.Fatalf("expected bounded half-budget, got %s", d)
	}
}

func TestR15LegacyUnknownEpochFailsClosed(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	p.ResearchEpoch = 0
	if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, connectorcontract.ErrPermissionDenied) {
		t.Fatalf("legacy unknown epoch accepted: %v", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactiveOffer(p), proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "legacy fixture"}))
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM proactivity_opportunities`).Scan(&n))
	if n != 0 {
		t.Fatal("legacy unknown epoch created output")
	}
}

func TestR15AllDeniedResolutionStillChecksEpoch(t *testing.T) {
	f := newResolutionFixture(t, false)
	var calls atomic.Int32
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		if calls.Add(1) == 1 {
			sqltest.Require(t, f.s.SetSettings(f.ctx, f.owner.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
			sqltest.Require(t, f.s.SetSettings(f.ctx, f.owner.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
		}
		return a, connectorcontract.ErrPermissionDenied
	})
	if _, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("empty survivor set bypassed epoch ABA: %v", err)
	}
	saved, err := f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if proactivitydata.Digest(saved) != proactivitydata.Digest(f.packet) {
		t.Fatal("epoch race changed durable packet")
	}
}

func TestR15SuccessfulSyncReopensOnlyUnevaluatedTransientSource(t *testing.T) {
	for _, mode := range []string{"recovered", "still-unavailable", "permanently-denied", "previously-evaluated"} {
		t.Run(mode, func(t *testing.T) {
			f := newResolutionFixture(t, false)
			if mode == "previously-evaluated" {
				sqltest.Require(t, f.s.FinishIdeas(f.ctx, claimDaily(t, f.s, f.work), f.packet, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "evaluated source"}))
				proactiveMessage(t, f.s, f.owner.SessionID, "A new independent local note.", time.Now().Add(-20*time.Minute))
				_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
				sqltest.Require(t, err)
				sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
				f.work, err = f.s.Claim(f.ctx, "local", time.Minute)
				sqltest.Require(t, err)
				f.packet, err = f.s.ProactivePacket(f.ctx, f.work)
				sqltest.Require(t, err)
			}
			f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
				if mode == "permanently-denied" {
					return a, connectorcontract.ErrPermissionDenied
				}
				return a, connectorcontract.ErrUnavailable
			})
			var p proactivitydata.Packet
			var err error
			if mode == "permanently-denied" {
				p, err = f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
			} else {
				p, err = resolveAfterTransientRetries(t, f)
			}
			sqltest.Require(t, err)
			quiet := proactivitydata.Selection{Reason: "local facts evaluated"}
			if admittedDay(t, f.s) != "" {
				sqltest.Require(t, f.s.FinishIdeas(f.ctx, claimDaily(t, f.s, f.work), p, proactivitydata.Proposal{}, quiet))
			} else {
				sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, p, proactivitydata.Proposal{}, quiet))
			}
			before := 1
			if mode == "previously-evaluated" {
				before = 2
			}
			// Availability in memory and the clock are not a new source observation.
			f.s.SetConnectorResearch(f.plans, allowResolutionSource)
			_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
			sqltest.Require(t, err)
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			var count int
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if count != before {
				t.Fatal("clock/config retried exhausted source")
			}
			// Only this committed sync advances verified_at; content identity stays.
			page := f.page
			page.Cursor = "successful-renewal"
			sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner))
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if mode == "permanently-denied" || mode == "previously-evaluated" {
				if count != before {
					t.Fatalf("renewal retried %s: %d", mode, count)
				}
				return
			}
			if count != before+1 {
				t.Fatalf("new successful sync did not reopen failed content: %d", count)
			}
			f.work, err = f.s.Claim(f.ctx, "recovered", time.Minute)
			sqltest.Require(t, err)
			f.packet, err = f.s.ProactivePacket(f.ctx, f.work)
			sqltest.Require(t, err)
			if mode == "still-unavailable" {
				f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
					return a, connectorcontract.ErrUnavailable
				})
				p, err = resolveAfterTransientRetries(t, f)
				sqltest.Require(t, err)
				if !p.ConnectorResolution.NoNewFacts {
					t.Fatal("failed recovery reevaluates old local facts")
				}
				sqltest.Require(t, f.s.Finish(f.ctx, f.work, "", ""))
			} else {
				p, err = f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
				sqltest.Require(t, err)
				if p.ConnectorResolution.NoNewFacts || len(p.ConnectorSources) != 2 {
					t.Fatal("recovered unseen sources were discarded")
				}
				sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "newly seen source evaluated"}))
			}
			_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
			sqltest.Require(t, err)
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if count != before+1 {
				t.Fatal("recovery event reused by later clock tick")
			}
			if mode == "recovered" {
				page.Cursor = "another-successful-renewal"
				sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "successful-renewal", page, f.owner))
				sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
				if count != before+1 {
					t.Fatal("already evaluated content renewed into another observation")
				}
			}
		})
	}
}
