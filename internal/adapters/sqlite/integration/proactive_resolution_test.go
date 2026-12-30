package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type resolutionFixture struct {
	connectorResearchFixture
	plans     []string
	work      workdata.Work
	packet    proactivitydata.Packet
	messageID string
}

func allowResolutionSource(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
	return a, nil
}

func newResolutionFixture(t *testing.T, memoryOnly bool) resolutionFixture {
	t.Helper()
	f := resolutionFixture{connectorResearchFixture: newConnectorResearchFixture(t)}
	f.page.Observations[0].Evidence = json.RawMessage(`{"text":"private-one-original"}`)
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
	job := f.job
	job.AccountID = "second-account"
	job.Plan = strings.Repeat("b", 64)
	sqltest.Require(t, f.s.ConfigureConnectorSync(f.ctx, []connectorcontract.SyncJob{job}))
	claim, err := f.s.ClaimConnectorSync(f.ctx, []string{job.Plan})
	sqltest.Require(t, err)
	auth := *f.page.Authorization
	auth.AccountID, auth.Plan = job.AccountID, job.Plan
	page := connectorcontract.SyncPage{Cursor: "one", Authorization: &auth, Observations: []connectorcontract.SyncObservation{{ID: "event2", Evidence: json.RawMessage(`{"text":"private-two-original"}`)}}}
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, claim, "events.list", "", page, f.owner))
	f.plans = []string{f.job.Plan, job.Plan}
	f.s.SetConnectorResearch(f.plans, allowResolutionSource)
	if memoryOnly {
		f.s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
			return proactivitydata.UserContext{Memory: "I enjoy small editable comparisons."}, nil
		})
	} else {
		f.messageID = proactiveMessage(t, f.s, f.owner.SessionID, "Prepare an editable comparison from my local notes.", time.Now().Add(-20*time.Minute))
	}
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	f.work, err = f.s.Claim(f.ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	if f.work.Kind != proactivitydata.WorkKind {
		t.Fatal("resolution fixture work not admitted")
	}
	f.packet, err = f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if len(f.packet.ConnectorSources) != 2 {
		t.Fatal("fixture requires two independent accounts")
	}
	// Seed historical derived drafts under each exact source. These rows model
	// earlier unpublished results, not outputs of the work being resolved.
	for _, source := range f.packet.ConnectorSources {
		marker := "private-one-history"
		if source.Authorization.AccountID == "second-account" {
			marker = "private-two-history"
		}
		one := proactivitydata.Packet{SessionID: f.owner.SessionID, ConnectorSources: []proactivitydata.ConnectorSource{source}}
		idea := sqltest.PersonalizedFixture()
		idea.Key = marker
		idea.Detail.Title = marker
		idea.EvidenceMessageIDs = nil
		idea.EvidenceConnectorIDs = []string{source.ID}
		fresh, err := f.s.FreshConnectorResearch(f.ctx, one.ConnectorSources)
		sqltest.Require(t, err)
		sqltest.Require(t, f.s.Write(fresh, func(tx *common.Tx) error {
			if err := ideasstore.ApplyProactiveIdeasWithConnectors(fresh, tx, f.owner.SessionID, []ideasdata.Proposal{idea}, time.Now(), one); err != nil {
				return err
			}
			refs, err := json.Marshal(one.ConnectorSources)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(fresh, `INSERT INTO proactivity_opportunities(session_id,opportunity_id,work_id,evidence_json,context_sha256,status,draft,reason,expires_at,connector_sources_json)
 VALUES(?1,?2,?3,'[]',?4,'suppressed',?2,'synthetic derived history',(strftime('%Y-%m-%d %H:%M:%f', 'now', '+1 hour') || '000000+00:00'),?5)`, f.owner.SessionID, marker, f.work.ID, f.packet.Signature, string(refs))
			return err
		}))
	}
	// Freeze a genuine full-fact packet that includes those existing drafts.
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		current, err := ideasstore.ProactivePacket(f.ctx, tx, f.owner.SessionID, f.packet.ObservedAt)
		if err != nil {
			return err
		}
		if current.Signature != f.packet.Signature {
			t.Fatal("history altered fact identity")
		}
		current.Evaluation = f.packet.Evaluation
		f.packet = current
		raw, err := json.Marshal(current)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(f.ctx, `UPDATE proactivity_checks SET packet_json=?2 WHERE work_id=?1`, f.work.ID, string(raw))
		return err
	}))
	return f
}

func assertResolutionPacket(t *testing.T, original, resolved proactivitydata.Packet, remaining, denied, unavailable int) {
	t.Helper()
	if resolved.ConnectorResolution == nil || resolved.ConnectorResolution.Version != 1 || resolved.ConnectorResolution.Denied != denied || resolved.ConnectorResolution.Unavailable != unavailable {
		t.Fatalf("wrong resolution: %+v", resolved.ConnectorResolution)
	}
	if len(resolved.ConnectorSources) != remaining || resolved.Signature != proactivitydata.ProactiveFactSignature(resolved, proactivitydata.ProactiveSourceIDs(resolved)) || proactivitydata.ProactiveFactSignature(resolved, nil) != proactivitydata.ProactiveFactSignature(original, nil) {
		t.Fatal("resolution lost surviving fact signature, local core or wrong survivor count")
	}
	if proactivitydata.Digest(resolved.Messages) != proactivitydata.Digest(original.Messages) || proactivitydata.Digest(resolved.UserContext) != proactivitydata.Digest(original.UserContext) {
		t.Fatal("resolution changed independent local evidence")
	}
}

// Transient failure is bounded within the same admitted work, before models.
func resolveAfterTransientRetries(t *testing.T, f resolutionFixture) (proactivitydata.Packet, error) {
	t.Helper()
	for attempt := 0; attempt < 2; attempt++ {
		work := f.work
		work.Failures = attempt
		if _, err := f.s.ResolveProactiveSources(f.ctx, work, f.packet); !errors.Is(err, connectorcontract.ErrUnavailable) {
			t.Fatalf("attempt %d must retry transient provider, got %v", attempt+1, err)
		}
		stored, err := f.s.ProactivePacket(f.ctx, work)
		sqltest.Require(t, err)
		if proactivitydata.Digest(stored) != proactivitydata.Digest(f.packet) {
			t.Fatal("transient retry committed source reduction")
		}
	}
	work := f.work
	work.Failures = 2
	resolved, err := f.s.ResolveProactiveSources(f.ctx, work, f.packet)
	if err == nil {
		stored, readErr := f.s.ProactivePacket(f.ctx, work)
		sqltest.Require(t, readErr)
		if proactivitydata.Digest(stored) != proactivitydata.Digest(resolved) || stored.ConnectorResolution == nil {
			t.Fatal("third-attempt decision not durable")
		}
	}
	return resolved, err
}

func assertResolutionPrivateHistory(t *testing.T, p proactivitydata.Packet, keepOne, keepTwo bool) {
	t.Helper()
	wire, err := json.Marshal(p)
	sqltest.Require(t, err)
	for _, test := range []struct {
		marker string
		keep   bool
	}{{"private-one-history", keepOne}, {"private-two-history", keepTwo}} {
		if strings.Contains(string(wire), test.marker) != test.keep {
			t.Fatalf("private history visibility %s keep=%v: %s", test.marker, test.keep, wire)
		}
	}
}

func TestProactiveResolutionPartialAndDurable(t *testing.T) {
	f := newResolutionFixture(t, false)
	var calls atomic.Int64
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		calls.Add(1)
		if a.AccountID == f.job.AccountID {
			return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
		}
		return a, nil
	})
	resolved, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	assertResolutionPacket(t, f.packet, resolved, 1, 1, 0)
	if resolved.ConnectorSources[0].Authorization.AccountID != "second-account" {
		t.Fatal("wrong account survived")
	}
	assertResolutionPrivateHistory(t, resolved, false, true)
	raw, err := json.Marshal(resolved)
	sqltest.Require(t, err)
	if strings.Contains(string(raw), "private-one-original") {
		t.Fatal("denied observation body survived")
	}
	stored, err := f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if proactivitydata.Digest(stored) != proactivitydata.Digest(resolved) {
		t.Fatal("returned resolution differs from stored packet")
	}
	before := calls.Load()
	again, err := f.s.ResolveProactiveSources(f.ctx, f.work, stored)
	sqltest.Require(t, err)
	if proactivitydata.Digest(again) != proactivitydata.Digest(resolved) || calls.Load() != before {
		t.Fatal("existing resolution was recomputed")
	}
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reopened.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		t.Error("resolved work unexpectedly reauthorized/reordered sources")
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
	})
	restored, err := reopened.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	restored, err = reopened.ResolveProactiveSources(f.ctx, f.work, restored)
	sqltest.Require(t, err)
	if proactivitydata.Digest(restored) != proactivitydata.Digest(resolved) {
		t.Fatal("restart changed resolution")
	}
	// A retry carrying the old pre-resolution packet cannot replace the decision,
	// even when the previously denied account becomes available again.
	f.s.SetConnectorResearch(f.plans, allowResolutionSource)
	if _, err = f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("stale original replaced durable resolution: %v", err)
	}
	stored, err = f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if proactivitydata.Digest(stored) != proactivitydata.Digest(resolved) {
		t.Fatal("failed retry changed the packet")
	}
}

func TestProactiveResolutionAllUnavailableKeepsLocalResearch(t *testing.T) {
	for _, memoryOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "messages", true: "memory"}[memoryOnly], func(t *testing.T) {
			f := newResolutionFixture(t, memoryOnly)
			f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
				if a.AccountID == f.job.AccountID {
					return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
				}
				return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
			})
			resolved, err := resolveAfterTransientRetries(t, f)
			sqltest.Require(t, err)
			assertResolutionPacket(t, f.packet, resolved, 0, 1, 1)
			assertResolutionPrivateHistory(t, resolved, false, false)
			wire, err := json.Marshal(resolved)
			sqltest.Require(t, err)
			if strings.Contains(string(wire), "private-one-original") || strings.Contains(string(wire), "private-two-original") {
				t.Fatal("unavailable bodies remain in local-only context")
			}
			idea := sqltest.PersonalizedFixture()
			idea.Key = "local-resolution-result"
			idea.EvidenceMessageIDs = nil
			if memoryOnly {
				idea.EvidenceContext = &ideasdata.ContextEvidence{Version: resolved.UserContext.Version, Quote: "small editable comparisons"}
			} else {
				idea.EvidenceMessageIDs = []string{f.messageID}
			}
			idea = reviewedLegacyIdea(t, idea)
			proposal := proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}
			sqltest.Require(t, resolved.Validate(proposal))
			f.work = claimDaily(t, f.s, f.work)
			sqltest.Require(t, f.s.FinishIdeas(f.ctx, f.work, resolved, proposal, proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "Continue with independently authorized local facts."}))
			var refs []proactivitydata.ConnectorSource
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT connector_sources_json FROM ideas WHERE idea_key=?1`, idea.Key).Scan(common.JsonInto(&refs)))
			if len(refs) != 0 {
				t.Fatal("local-only result inherited denied provenance")
			}
			if _, err = f.s.IdeaDetail(f.ctx, ideasstore.PersonalizedIdeaID(f.owner.SessionID, idea.Key)); err != nil {
				t.Fatalf("local-only completed result unavailable: %v", err)
			}
		})
	}
}

func TestProactiveResolutionCannotChangeCheckpointEvidence(t *testing.T) {
	f := newResolutionFixture(t, false)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, f.work, json.RawMessage(`{"version":1,"stage":"preparing","modelInFlight":true}`)))
	f.s.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
	})
	if _, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("checkpoint evidence silently downgraded: %v", err)
	}
	unchanged, err := f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if proactivitydata.Digest(unchanged) != proactivitydata.Digest(f.packet) {
		t.Fatal("checkpoint packet changed on failure")
	}
}

func TestProactiveResolutionWaitAllowsWritersAndRechecks(t *testing.T) {
	for _, change := range []string{"unrelated_writer", "session_epoch", "message", "protected_body", "plans"} {
		t.Run(change, func(t *testing.T) {
			f := newResolutionFixture(t, false)
			entered := make(chan struct{})
			release := make(chan struct{})
			var signal, releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			f.s.SetConnectorResearch(f.plans, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
				signal.Do(func() { close(entered) })
				select {
				case <-release:
					return a, nil
				case <-ctx.Done():
					return connectorcontract.SyncAuthorization{}, ctx.Err()
				}
			})
			type result struct {
				packet proactivitydata.Packet
				err    error
			}
			finished := make(chan result, 1)
			go func() { p, e := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); finished <- result{p, e} }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("authorization did not begin")
			}
			writer := make(chan error, 1)
			go func() {
				var err error
				switch change {
				case "unrelated_writer":
					_, err = f.s.CreateSession(f.ctx, chatdata.SessionInput{Title: "Concurrent front-end writer", Kind: chatdata.SessionSideChat})
				case "session_epoch":
					err = f.s.SetSettings(f.ctx, f.owner.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"})
					if err == nil {
						err = f.s.SetSettings(f.ctx, f.owner.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"})
					}
				case "message":
					err = f.s.Write(f.ctx, func(tx *common.Tx) error {
						return transaction.AppendEventAt(f.ctx, tx, f.owner.SessionID, "", "message.created", "My local facts changed while authorization was pending.", "user", nil, recorderr.NewID(), time.Now())
					})
				case "protected_body":
					page := f.page
					page.Cursor = "changed"
					page.Observations = []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"different-current-private-one"}`)}}
					err = f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner)
				case "plans":
					f.s.SetConnectorResearch(nil, allowResolutionSource)
				}
				writer <- err
			}()
			select {
			case err := <-writer:
				sqltest.Require(t, err)
			case <-time.After(2 * time.Second):
				unblock()
				<-finished
				t.Fatal("authorization wait held a writer/database lock")
			}
			unblock()
			var got result
			select {
			case got = <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("resolution did not finish after authorization")
			}
			if change == "unrelated_writer" || change == "message" {
				sqltest.Require(t, got.err)
				assertResolutionPacket(t, f.packet, got.packet, 2, 0, 0)
			} else if change == "protected_body" || change == "plans" {
				sqltest.Require(t, got.err)
				remaining, denied := 1, 1
				if change == "plans" {
					remaining, denied = 0, 2
				}
				assertResolutionPacket(t, f.packet, got.packet, remaining, denied, 0)
				assertResolutionPrivateHistory(t, got.packet, false, change != "plans")
				raw, err := json.Marshal(got.packet)
				sqltest.Require(t, err)
				if strings.Contains(string(raw), "private-one-original") || strings.Contains(string(raw), "different-current-private-one") {
					t.Fatal("changed source was restored or replaced before model")
				}
				stored, err := f.s.ProactivePacket(f.ctx, f.work)
				sqltest.Require(t, err)
				if proactivitydata.Digest(stored) != proactivitydata.Digest(got.packet) {
					t.Fatal("source reduction not durable")
				}
			} else {
				if !errors.Is(got.err, recorderr.ErrConflict) {
					t.Fatalf("%s changed while authorization was pending but old evidence was accepted: %v", change, got.err)
				}
				unchanged, err := f.s.ProactivePacket(f.ctx, f.work)
				sqltest.Require(t, err)
				if proactivitydata.Digest(unchanged) != proactivitydata.Digest(f.packet) {
					t.Fatal("conflicting resolution changed persisted evidence")
				}
			}
		})
	}
}

func TestProactiveResolutionRejectsAlteredResolvedCheckpoint(t *testing.T) {
	f := newResolutionFixture(t, false)
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		if a.AccountID == f.job.AccountID {
			return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
		}
		return a, nil
	})
	resolved, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, f.work, json.RawMessage(`{"version":1,"stage":"preparing","modelInFlight":true}`)))
	for _, alteration := range []string{"restore_denied_source", "drop_surviving_source", "erase_resolution"} {
		t.Run(alteration, func(t *testing.T) {
			changed := resolved
			switch alteration {
			case "restore_denied_source":
				changed.ConnectorSources = f.packet.ConnectorSources
			case "drop_surviving_source":
				changed.ConnectorSources = nil
			case "erase_resolution":
				changed.ConnectorSources = nil
				changed.ConnectorResolution = nil
			}
			returned, err := f.s.ResolveProactiveSources(f.ctx, f.work, changed)
			if err == nil && proactivitydata.Digest(returned) != proactivitydata.Digest(resolved) {
				t.Fatal("checkpoint replay returned caller-altered evidence instead of rejecting it or restoring its durable decision")
			}
			if err != nil && !errors.Is(err, recorderr.ErrConflict) && !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatalf("unexpected rejection: %v", err)
			}
			stored, err := f.s.ProactivePacket(f.ctx, f.work)
			sqltest.Require(t, err)
			if proactivitydata.Digest(stored) != proactivitydata.Digest(resolved) {
				t.Fatal("altered checkpoint changed persisted resolution")
			}
		})
	}
}
