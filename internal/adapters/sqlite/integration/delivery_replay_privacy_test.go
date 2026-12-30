package integration_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestR8AcceptanceTwoReopensAndDuplicateDelivery(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	offer := proactiveOffer(p)
	due := time.Now().Add(10 * time.Minute)
	offer.Opportunities[0].NotBefore = &due
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, offer, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "requested useful comparison"}))
	s.Close()
	for i := 0; i < 2; i++ {
		reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
		sqltest.Require(t, err)
		acceptLegacyDelivery(t, reopened)
		sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, due.Add(time.Duration(i)*time.Second)))
		sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, due.Add(time.Duration(i+1)*time.Second)))
		messages, err := reopened.Messages(ctx, w.SessionID, 100)
		sqltest.Require(t, err)
		if len(messages) != 2 {
			t.Fatalf("reopen %d produced %d messages", i, len(messages))
		}
		reopened.Close()
	}
}

func TestR8AcceptanceAuthorizationAndExpiration(t *testing.T) {
	for _, scenario := range []string{"disabled_before_apply", "disabled_before_send", "archived", "expired", "side_context"} {
		t.Run(scenario, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			offer := proactiveOffer(p)
			selection := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}
			if scenario == "disabled_before_apply" {
				sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
			}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, offer, selection))
			tick := time.Now().Add(time.Minute)
			switch scenario {
			case "disabled_before_send":
				sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
			case "archived":
				_, err := s.Pool.ExecContext(ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, w.SessionID)
				sqltest.Require(t, err)
			case "expired":
				tick = time.Now().Add(2 * time.Hour)
			case "side_context":
				side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "private side", Kind: chatdata.SessionSideChat})
				sqltest.Require(t, err)
				proactiveMessage(t, s, side.ID, "Unrelated private rejection", time.Now())
			}
			sqltest.Require(t, s.Tick(ctx, tick))
			acceptLegacyDelivery(t, s)
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, tick))
			messages, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			want := 1
			if scenario == "side_context" {
				want = 2
			}
			if len(messages) != want {
				t.Fatalf("%s messages=%d want=%d", scenario, len(messages), want)
			}
		})
	}
}

func TestR8AcceptanceSilentAndInternalHTTP(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	instance := httptest.NewServer(server.New(s, server.Config{}))
	defer instance.Close()
	removed, err := instance.Client().Get(instance.URL + "/api/v1/sessions/" + w.SessionID + "/work")
	sqltest.Require(t, err)
	removed.Body.Close()
	if removed.StatusCode != http.StatusNotFound {
		t.Fatalf("removed public work route returned %d", removed.StatusCode)
	}
	response, err := instance.Client().Get(instance.URL + "/api/v1/activity")
	sqltest.Require(t, err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	sqltest.Require(t, err)
	if response.StatusCode != http.StatusOK || strings.Contains(string(body), w.ID) || strings.Contains(string(body), "proactivity") {
		t.Fatalf("private work leaked: %s", body)
	}
	if _, err := s.Submit(ctx, workdata.Submission{SessionID: w.SessionID, Kind: "proactivity", Text: "force internal work"}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("public internal submit: %v", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactiveOffer(p), proactivitydata.Selection{Reason: "nothing useful now"}))
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 1 {
		t.Fatalf("suppression emitted chat: %+v", messages)
	}
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	if status != "suppressed" {
		t.Fatal(status)
	}
}

// A pre-upgrade queued research result has no row in the new context table.
// It must not be delivered after a newer explicit user refusal.
func TestR8AcceptanceLegacyUnboundResearchRejectsStaleDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	proactiveMessage(t, s, primary.ID, "Please help compare my plan", time.Now().Add(-5*time.Minute))
	_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "research", Text: "old queued research"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "old-version", time.Minute)
	sqltest.Require(t, err)
	// Deliberately model an already accepted old checkpoint, without ResearchContext.
	sqltest.Require(t, s.FinishResearch(ctx, w, "Old suggestion that is no longer wanted", "useful at the old observation"))
	proactiveMessage(t, s, primary.ID, "Already handled. Do not follow up.", time.Now())
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
	messages, err := s.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 {
		t.Fatalf("stale unbound legacy research delivered after explicit rejection: %+v", messages)
	}
}

func TestR8AcceptanceInternalCancellationStaysPrivate(t *testing.T) {
	s, ctx, w, _ := proactiveFixture(t)
	instance := httptest.NewServer(server.New(s, server.Config{}))
	defer instance.Close()
	response, err := instance.Client().Post(instance.URL+"/api/v1/work/"+w.ID+"/cancel", "application/json", strings.NewReader("{}"))
	sqltest.Require(t, err)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("removed work cancellation returned %d", response.StatusCode)
	}
	sqltest.Require(t, s.CancelWork(ctx, w.ID))
	var terminal string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, w.ID).Scan(&terminal))
	if terminal != "cancelled" {
		t.Fatalf("private work was not cancelled: %s", terminal)
	}
	var public int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM chat_events e JOIN session_events se USING(event_seq) WHERE se.session_id=?1 AND e.kind='work'`, w.SessionID).Scan(&public))
	if public != 0 {
		t.Fatalf("cancel internal work emitted %d public work events (HTTP %d)", public, response.StatusCode)
	}
}

func TestR8AcceptanceSuppressedOpportunityCanBeReconsidered(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactiveOffer(p), proactivitydata.Selection{Reason: "not useful at the old observation"}))
	id := proactiveMessage(t, s, w.SessionID, "The comparison is useful now; please show it.", time.Now())
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
	next, err := s.Claim(ctx, "reconsider", time.Minute)
	sqltest.Require(t, err)
	packet, err := s.ProactivePacket(ctx, next)
	sqltest.Require(t, err)
	offer := proactiveOffer(packet)
	offer.Opportunities[0].Evidence = []proactivitydata.Citation{{MessageID: id, Quote: "The comparison is useful now; please show it."}}
	sqltest.Require(t, s.FinishProactivity(ctx, next, packet, offer, proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "the user's new request changes current relevance"}))
	acceptLegacyDelivery(t, s)
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 {
		t.Fatalf("previous suppression permanently blocked newly selected same outcome: messages=%d want=3", len(messages))
	}
}
