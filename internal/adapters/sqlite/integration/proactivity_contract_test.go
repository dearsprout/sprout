package integration_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestResearchContextCurrentPacketRejectsHistoricalAndCrossSessionEvidence(t *testing.T) {
	for _, mode := range []string{"current", "missing_context", "missing_local", "old_local", "another_session", "connector_evidence", "connector_epoch", "old_public", "old_capability"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			proactiveMessage(t, s, session.ID, "Please research this explicitly.", time.Now())
			_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "research", Text: "Check the requested topic"})
			sqltest.Require(t, err)
			w, err := s.Claim(ctx, "research-contract", time.Minute)
			sqltest.Require(t, err)
			p, err := s.ResearchContext(ctx, w)
			sqltest.Require(t, err)
			if !transaction.ScopedResearchPacketValid(p, w.SessionID) || len(p.LocalResearch.Sources()) == 0 {
				t.Fatal("current research has no local ownership proof")
			}
			switch mode {
			case "missing_local":
				p.LocalResearch = nil
			case "old_local":
				p.LocalResearch.Version = 0
			case "another_session":
				p.SessionID = "another-session"
			case "connector_evidence":
				p.ConnectorSources = []proactivitydata.ConnectorSource{{SessionID: w.SessionID}}
			case "connector_epoch":
				p.ResearchEpoch = 1
			case "old_public":
				p.Research = &proactivitydata.Research{Version: 1}
			case "old_capability":
				p.CapabilityResearch = &proactivitydata.CapabilityResearch{Version: 1, SessionID: w.SessionID}
			}
			_, err = s.Pool.ExecContext(ctx, `UPDATE research_contexts SET packet_json=?2 WHERE work_id=?1`, w.ID, common.JsonBind(p))
			sqltest.Require(t, err)
			if mode == "missing_context" {
				_, err = s.Pool.ExecContext(ctx, `DELETE FROM research_contexts WHERE work_id=?1`, w.ID)
				sqltest.Require(t, err)
			}
			_, err = s.ResearchContext(ctx, w)
			if mode == "current" {
				sqltest.Require(t, err)
			} else if !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatal("invalid current research context accepted", err)
			}
			messages, err := s.Messages(ctx, w.SessionID, 20)
			sqltest.Require(t, err)
			if len(messages) != 1 || messages[0].Text != "Please research this explicitly." {
				t.Fatal("rejected research changed user messages", messages)
			}
		})
	}
}

func TestPublicResearchNeverGrantsProofToSnippetEvidence(t *testing.T) {
	s, ctx := sqltest.Database(t)
	old := proactivitydata.PublicSource{QueryVersion: 1, TopicID: "science", URL: "https://example.org/source", Notes: "Unverified search snippet", RetrievedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	calls := 0
	s.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
		calls++
		return publicweb.Page{}, recorderr.ErrInvalid
	})
	if proactivitydata.PublicResearchProven(ctx, "session", []proactivitydata.PublicSource{old}) {
		t.Fatal("snippet acquired proof")
	}
	if _, err := s.FreshPublicResearch(ctx, "session", []proactivitydata.PublicSource{old}); !errors.Is(err, recorderr.ErrInvalid) || calls != 0 {
		t.Fatal("old evidence triggered a new external read", err, calls)
	}
}

func TestProactivityApplyRejectsHistoricalMaintenanceBeforeReading(t *testing.T) {
	for _, version := range []int{0, 1, 3} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: version}
			calls := 0
			s.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
				calls++
				return publicweb.Page{}, recorderr.ErrInvalid
			})
			err := s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "No new output"})
			if !errors.Is(err, recorderr.ErrInvalid) || calls != 0 {
				t.Fatal("historical maintenance reached apply", err, calls)
			}
			var status string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, w.ID).Scan(&status))
			if status != "running" {
				t.Fatal("invalid maintenance changed work state", status)
			}
		})
	}
}
