package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	proactivitytools "github.com/dearsprout/sprout/internal/features/proactivity/tools"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestProactivityGuidanceReplacesClearsAndReschedules(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	at := p.ObservedAt
	finish := func(w workdata.Work, p data.Packet) {
		selection := data.Selection{Reason: "等几天", NextCheckAt: at.Add(6 * 24 * time.Hour).Format(time.RFC3339)}
		if admittedDay(t, s) != "" {
			sqltest.Require(t, s.FinishIdeas(ctx, claimDaily(t, s, w), p, data.Proposal{}, selection))
			return
		}
		sqltest.Require(t, s.FinishProactivity(ctx, w, p, data.Proposal{}, selection))
	}
	finish(w, p)
	index := tool.New[roles.Entry]()
	tools := proactivitytools.Tools{Preferences: s, Registration: &roles.Registration{Entries: index}}
	tools.RegisterPreferences()
	// A preference stated in another chat applies to the main chat.
	side := w
	side.SessionID = record.NewID()
	call := func(name, raw string) (workdata.Settings, error) {
		entry := index.Get(name)
		args, err := tool.ParseArguments(entry.Fields, raw)
		sqltest.Require(t, err)
		value, err := entry.Handle(ctx, roles.Invocation{Work: side}, args)
		if err != nil {
			return workdata.Settings{}, err
		}
		return value.(workdata.Settings), nil
	}
	if pref, err := call("followup.get", "{}"); err != nil || pref.Guidance != "" || !pref.Followups {
		t.Fatal("old settings", pref, err)
	}
	if _, err := call("followup.set", `{"guidance":"`+strings.Repeat("文", 1001)+`"}`); err == nil {
		t.Fatal("unbounded guidance")
	}
	for _, tc := range []struct{ change, want string }{
		{`{"guidance":"漫画写完一集就问要不要续"}`, "漫画写完一集就问要不要续"},
		{`{"guidance":"周末别提"}`, "周末别提"},
		{`{"quiet_from":"00:00","quiet_to":"06:00"}`, "周末别提"},
		{`{"guidance":""}`, ""},
		{`{"followups":true}`, ""},
	} {
		if tc.change == `{"followups":true}` {
			_, err := call("followup.set", `{"followups":false}`)
			sqltest.Require(t, err)
			observationAt(t, s, at.Add(time.Hour), false)
		}
		_, err := call("followup.set", tc.change)
		sqltest.Require(t, err)
		saved, err := call("followup.get", "{}")
		sqltest.Require(t, err)
		observationAt(t, s, at.Add(30*time.Minute-time.Second), false)
		at = at.Add(30 * time.Minute)
		next, current := observationAt(t, s, at, true)
		if saved.Guidance != tc.want || current.FollowupGuidance != tc.want || current.QuietFrom != saved.QuietFrom || !current.CheckDue || current.NewFacts || admittedDay(t, s) != "" {
			t.Fatal("incorrect preference or daily admission")
		}
		finish(next, current)
	}
	scene, packet := observationAt(t, s, at.Add(24*time.Hour), true)
	if scene.Kind != "ideas" || packet.NewFacts {
		t.Fatal("calendar pass must stay silent")
	}
}

func TestProactivityOldDecisionAndScheduledNoChange(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	at := p.ObservedAt
	sqltest.Require(t, s.FinishIdeas(ctx, claimDaily(t, s, w), p, data.Proposal{}, data.Selection{Reason: "quiet"}))
	_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_checks SET decision_json='{"opportunities":[]}',packet_json=json_remove(packet_json,'$.localTime','$.timeZone','$.newFacts','$.checkDue')`)
	sqltest.Require(t, err)
	observationAt(t, s, at.Add(12*time.Hour-time.Second), false)
	w, p = observationAt(t, s, at.Add(12*time.Hour), true)
	if !p.CheckDue || p.NewFacts || admittedDay(t, s) != "" {
		t.Fatal("timer counted as new evidence")
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, data.Proposal{}, data.Selection{Reason: "quiet", NextCheckAt: at.Add(25 * time.Hour).Format(time.RFC3339Nano)}))
	scene, packet := observationAt(t, s, at.Add(24*time.Hour), true)
	if scene.Kind != "ideas" || packet.NewFacts || packet.CheckDue {
		t.Fatal("calendar work changed the followup")
	}
	sqltest.Require(t, s.FinishIdeas(ctx, scene, packet, data.Proposal{}, data.Selection{Reason: "no useful scene"}))
	w, p = observationAt(t, s, at.Add(25*time.Hour), true)
	if w.Kind != "proactivity" || p.NewFacts || admittedDay(t, s) != "" {
		t.Fatal("unchanged timer generated new ideas")
	}
}

func currentFollowup(t *testing.T, s *sqlite.Store, sid string, at time.Time) data.Packet {
	t.Helper()
	var p data.Packet
	ctx := t.Context()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var err error
		p, err = transaction.BackgroundPacket(ctx, tx, sid, at, true)
		return err
	}))
	return proactivity.ModelPacket(p)
}

func TestProactivityAppOnlyOfferAndStaleDelivery(t *testing.T) {
	for _, mode := range []string{"deliver", "delete", "change", "delete_before_resume", "delete_during_review", "suppress"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, Guidance: "完成后问我"}))
			app, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "连载漫画", Kind: chatdata.SessionApp})
			sqltest.Require(t, err)
			src := sqltest.DynamicScheduleFixture
			src.InitialState = json.RawMessage(`{"episodes":[{"title":"第一集"},{"title":"第二集"}],"token":"PRIVATE_CANARY","image":"data:image/jpeg;base64,ABC"}`)
			_, err = sqltest.SeedDynamicPage(ctx, s, app.ID, src)
			sqltest.Require(t, err)
			at := time.Now().UTC()
			w, p := observationAt(t, s, at, true)
			if mode == "delete_before_resume" {
				sqltest.Require(t, s.DeleteSession(ctx, app.ID))
				if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, record.ErrConflict) {
					t.Fatal("deleted app survived snapshot validation", err)
				}
				return
			}
			if len(p.Apps) != 1 || p.Apps[0].ID != app.ID || p.Apps[0].LastUsedAt != nil || !strings.Contains(p.Apps[0].Content, "第二集") || strings.Contains(p.Apps[0].Content, "CANARY") || strings.Contains(p.Apps[0].Content, "base64") {
				t.Fatal("invalid live app projection")
			}
			o := data.Opportunity{Key: "comic", Kind: "offer", Reason: "刚完成", Text: "要接着做第三集吗？", ExpiresAt: at.Add(time.Hour), EvidenceApps: []data.AppCitation{{AppID: app.ID, Quote: "第二集"}}}
			proposal := data.Proposal{Opportunities: []data.Opportunity{o}}
			sqltest.Require(t, p.Validate(proposal))
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, data.Selection{Keys: []string{"comic"}, Reason: "有进展"}))
			switch mode {
			case "delete":
				sqltest.Require(t, s.DeleteSession(ctx, app.ID))
			case "change":
				_, err = s.Pool.ExecContext(ctx, `UPDATE apps SET state_json='{"episodes":[{"title":"第一集"}]}', revision=revision+1 WHERE app_id=?`, app.ID)
				sqltest.Require(t, err)
			}
			calls := 0
			s.SetProactiveDeliveryReviewer(func(_ context.Context, packet data.DeliveryPacket) (data.DeliveryDecision, error) {
				calls++
				if len(packet.EvidenceApps) != 1 || packet.Context.FollowupGuidance != "完成后问我" || !packet.Context.AppCitationsValid(packet.EvidenceApps) {
					t.Fatal("missing delivery evidence")
				}
				if mode == "delete_during_review" {
					sqltest.Require(t, s.DeleteSession(ctx, app.ID))
				}
				if mode == "suppress" {
					return data.DeliveryDecision{Reason: "已安排下一集"}, nil
				}
				return data.DeliveryDecision{Send: true, Text: o.Text}, nil
			})
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, at.Add(time.Minute)))
			var state string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&state))
			current := currentFollowup(t, s, primary.ID, at.Add(time.Minute))
			switch mode {
			case "deliver":
				if calls != 1 || state != "delivered" || current.LastDeliveredAt == nil || len(current.History) != 1 || current.History[0].DeliveredAt == nil || current.History[0].UserSpokeAfter == nil || *current.History[0].UserSpokeAfter {
					t.Fatal("missing unanswered delivery")
				}
				proactiveMessage(t, s, primary.ID, "好", at.Add(2*time.Minute))
				current = currentFollowup(t, s, primary.ID, at.Add(3*time.Minute))
				if !*current.History[0].UserSpokeAfter {
					t.Fatal("later user speech missing")
				}
			case "suppress":
				if calls != 1 || state != "suppressed" || len(current.History) != 1 || current.History[0].DeliveryReason != "已安排下一集" {
					t.Fatal("lost delivery reason")
				}
			default:
				if state != "stale" || calls != map[bool]int{true: 1}[mode == "delete_during_review"] || len(current.History) != 0 {
					t.Fatal("stale app draft visible", state, calls)
				}
				if mode == "change" {
					_, updated := observationAt(t, s, at.Add(3*time.Hour), true)
					if !updated.NewFacts || updated.Trigger.Apps == p.Trigger.Apps {
						t.Fatal("app change lost")
					}
				}
			}
		})
	}
}

func TestProactivityCandidateReviewSurvivesNextCheck(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	proposal := proactiveOffer(p)
	o := proposal.Opportunities[0]
	selection := data.Selection{Reason: "稍后", Rejections: []data.Rejection{{Key: o.Key, Reason: "今天用户在忙"}}, NextCheckAt: p.ObservedAt.Add(time.Minute).Format(time.RFC3339)}
	sqltest.Require(t, s.FinishIdeas(ctx, claimDaily(t, s, w), p, proposal, selection))
	var next, reason string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT decision_json->>'nextCheckAt',decision_json->>'reason' FROM proactivity_checks`).Scan(&next, &reason))
	if next != p.ObservedAt.Add(30*time.Minute).Format(time.RFC3339Nano) || reason != selection.Reason {
		t.Fatal(next, reason)
	}
	at := p.ObservedAt.Add(30 * time.Minute)
	observationAt(t, s, at.Add(-time.Second), false)
	w, p = observationAt(t, s, at, true)
	if len(p.History) != 1 || p.History[0].Reason != o.Reason || p.History[0].ReviewReason != "今天用户在忙" {
		t.Fatal("review reason not attached to candidate")
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, data.Selection{Keys: []string{o.Key}, Reason: "现在合适"}))
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	if status != "pending" {
		t.Fatal("a previous rejection permanently vetoed an offer")
	}
}
