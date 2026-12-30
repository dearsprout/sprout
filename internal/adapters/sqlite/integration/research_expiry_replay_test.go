package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestR12IndependentIdeaExpiryPreservesHistoryAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, e := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, e)
	retrieved := time.Now().Add(-24*time.Hour + 4*time.Second)
	research, source := r12Research(retrieved)
	r12PublicReader(s, source)
	p := r10IndependentIdea("markdown")
	p.EvidenceSourceIDs = []string{source.ID}
	p = reviewedLegacyIdea(t, p)
	fresh, err := s.FreshPublicResearch(ctx, primary.ID, []proactivitydata.PublicSource{source})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(fresh, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(fresh, tx, primary.ID, []ideasdata.Proposal{p}, retrieved, research)
	}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	input := ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID()}
	first, e := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, e)
	if _, e = s.Pool.ExecContext(ctx, `UPDATE ideas SET public_sources_json='[]' WHERE idea_id=?1`, id); e == nil {
		t.Fatal("published citation was mutable")
	}
	time.Sleep(time.Until(source.ExpiresAt) + 50*time.Millisecond)
	if _, e = s.IdeaDetail(ctx, id); !errors.Is(e, recorderr.ErrNotFound) {
		t.Fatal("expired detail visible", e)
	}
	catalog, e := s.IdeaCatalog(ctx)
	sqltest.Require(t, e)
	if len(catalog) != 1 {
		t.Fatal("expired card in live catalog")
	}
	var packet proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var e error
		packet, e = ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		return e
	}))
	if len(packet.Ideas) != 1 || len(packet.IdeaHistory) != 1 || !packet.IdeaHistory[0].Active || packet.IdeaHistory[0].Available || packet.IdeaHistory[0].UnavailableReason == "" || !packet.IdeaHistory[0].Activated {
		t.Fatalf("history and active catalog disagree: %+v", packet.IdeaHistory)
	}
	replay, e := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, e)
	if replay.ID != first.ID {
		t.Fatal("expiry broke completed request replay")
	}
	input.RequestID = recorderr.NewID()
	if _, e = s.ExecuteIdea(ctx, id, input); !errors.Is(e, recorderr.ErrNotFound) {
		t.Fatal("expired card newly activated", e)
	}
	artifacts, e := s.Artifacts(ctx, first.App.ID)
	sqltest.Require(t, e)
	if len(artifacts) != 1 {
		t.Fatal("expiry removed existing artifact")
	}
	other, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "Another conversation", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	if _, e = sqltest.ReadIdeaFixture(s, ctx, id, other.ID, first.ID); !errors.Is(e, recorderr.ErrNotFound) {
		t.Fatal("execution provenance crossed conversations", e)
	}
}

func TestR12IndependentSourceExpiryAndForgeryBlockDelivery(t *testing.T) {
	for _, mode := range []string{"expiry", "tampered", "wrong-session"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			retrieved := time.Now().UTC()
			research, source := r12Research(retrieved)
			r12PublicReader(s, source)
			p.Research = research
			proposal := proactiveOffer(p)
			proposal.Opportunities[0].EvidenceSourceIDs = []string{source.ID}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{proposal.Opportunities[0].Key}, Reason: "Cited useful result"}))
			now := time.Now()
			if mode == "expiry" {
				now = source.ExpiresAt.Add(time.Second)
			}
			if mode == "tampered" {
				_, e := s.Pool.ExecContext(ctx, `UPDATE proactivity_opportunities SET public_sources_json=json_set(public_sources_json,'$[0].notes',json('"changed source text"')) WHERE work_id=?1`, w.ID)
				sqltest.Require(t, e)
			}
			var key string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT delivery_id FROM proactivity_opportunities WHERE work_id=?1`, w.ID).Scan(&key))
			sessionID := w.SessionID
			if mode == "wrong-session" {
				side, e := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
				sqltest.Require(t, e)
				sessionID = side.ID
			}
			sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
				allowed, e := transaction.ValidateProactiveDelivery(ctx, tx, key, sessionID, now)
				if allowed {
					t.Error("untrusted/expired/cross-session source delivered")
				}
				return e
			}))
			if mode != "wrong-session" {
				// A missing turn proof rejects everything; also drive the real
				// dispatcher to prove these sources fail before model review.
				reviews := 0
				s.SetProactiveDeliveryReviewer(func(_ context.Context, current proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
					reviews++
					return proactivitydata.DeliveryDecision{Send: true, Text: current.Draft}, nil
				})
				sqltest.Require(t, s.DispatchProactiveDelivery(ctx, now))
				if reviews != 0 {
					t.Fatal("untrusted/expired source reached delivery review")
				}
			}
			messages, e := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, e)
			if len(messages) != 1 {
				t.Fatal("validation emitted a message")
			}
		})
	}
}
