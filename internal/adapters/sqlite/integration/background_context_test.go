package integration_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestBackgroundContextLazySnapshotAndFullVersion(t *testing.T) {
	s, ctx := sqltest.Database(t)
	calls := 0
	memory := strings.Repeat("\u8bb0", 10000) + "tail-a"
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		calls++
		return proactivitydata.UserContext{Memory: memory}, nil
	})
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	if calls != 0 {
		t.Fatal("foreground write read private context")
	}
	var first proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var e error
		first, e = ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if e != nil {
			return e
		}
		memory = strings.TrimSuffix(memory, "tail-a") + "tail-b"
		again, e := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if e != nil {
			return e
		}
		if first.Signature != again.Signature || calls != 1 {
			t.Fatal("transaction context changed")
		}
		return nil
	}))
	if len(first.UserContext.Memory) > 24576 || !utf8.ValidString(first.UserContext.Memory) {
		t.Fatal("invalid bounded memory")
	}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		next, e := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if e != nil {
			return e
		}
		if next.UserContext.Memory != first.UserContext.Memory || next.Signature == first.Signature {
			t.Fatal("truncated tail did not invalidate context")
		}
		return nil
	}))
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{}, errors.New("unreadable")
	})
	_, err = s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	proactiveMessage(t, s, primary.ID, "Please compare options", time.Now().Add(-time.Hour))
	setObservationMorning(t, s)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	if _, err = s.Claim(ctx, "worker", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("unavailable memory admitted work: %v", err)
	}
}

func TestBackgroundMemoryChangeReviewedAtDelivery(t *testing.T) {
	for _, phase := range []string{"apply", "delivery", "unavailable"} {
		t.Run(phase, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "resnapshot"}))
			memory := "Prefer concise comparisons"
			broken := false
			s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
				if broken {
					return proactivitydata.UserContext{}, errors.New("unreadable")
				}
				return proactivitydata.UserContext{Memory: memory}, nil
			})
			sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
			w, err := s.Claim(ctx, "next", time.Minute)
			sqltest.Require(t, err)
			p, err = s.ProactivePacket(ctx, w)
			sqltest.Require(t, err)
			proposal := proactiveOffer(p)
			selection := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}
			if phase != "apply" {
				sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, selection))
			}
			reviews := 0
			s.SetProactiveDeliveryReviewer(func(_ context.Context, current proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				reviews++
				if current.Context.UserContext == nil || current.Context.UserContext.Memory != "Do not offer comparisons" {
					t.Error("review lacks current memory")
				}
				return proactivitydata.DeliveryDecision{}, nil
			})
			memory = "Do not offer comparisons"
			broken = phase == "unavailable"
			if phase == "apply" {
				sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, selection))
			}
			sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
			if (phase != "unavailable" && reviews != 1) || (phase == "unavailable" && reviews != 0) {
				t.Fatalf("phase %s reviews=%d", phase, reviews)
			}
			msgs, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			if len(msgs) != 1 {
				t.Fatal("old memory produced chat", msgs)
			}
		})
	}
}

func TestBackgroundMemoryOnlyIdeaAndInstanceIsolation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Memory: "I enjoy short fiction exercises."}, nil
	})
	setObservationMorning(t, s)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	work, err := s.Claim(ctx, "memory", time.Minute)
	sqltest.Require(t, err)
	packet, err := s.ProactivePacket(ctx, work)
	sqltest.Require(t, err)
	idea := sqltest.PersonalizedFixture()
	idea.EvidenceMessageIDs = nil
	idea.EvidenceContext = &ideasdata.ContextEvidence{Version: packet.UserContext.Version, Quote: "short fiction exercises"}
	idea = reviewedLegacyIdea(t, idea)
	work = claimDaily(t, s, work)
	sqltest.Require(t, s.FinishIdeas(ctx, work, packet, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}, proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "personal fit"}))
	catalog, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(catalog) != 2 {
		t.Fatal("memory-backed idea missing")
	}
	messages, err := s.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatal("memory authorized chat")
	}
	var apps int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&apps))
	if apps != 0 {
		t.Fatal("idea auto-activated")
	}
	other, otherCtx := sqltest.Database(t)
	op, err := other.EnsurePrimarySession(otherCtx)
	sqltest.Require(t, err)
	other.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Memory: "Other account"}, nil
	})
	sqltest.Require(t, other.Write(otherCtx, func(tx *common.Tx) error {
		p, e := ideasstore.ProactivePacket(otherCtx, tx, op.ID, time.Now())
		if e != nil {
			return e
		}
		if p.UserContext.Memory != "Other account" || p.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}) == nil {
			t.Fatal("cross-instance evidence accepted")
		}
		return nil
	}))
}

func TestFeedMemoryPrivateSnapshotAndStaleFinal(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unchanged", true: "changed"}[changed], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			memory := "Private preference for short fiction"
			s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) { return proactivitydata.UserContext{Memory: memory}, nil })
			var run feeddata.Run
			sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
				var err error
				run, err = feedstore.SubmitFeedRun(ctx, tx, feeddata.RunRequest{ID: recorderr.NewID(), SessionID: primary.ID, Instruction: feeddata.ScheduledBrief, Model: "fixture"}, feedstore.FeedAdmission{Trigger: feeddata.TriggerBriefChanged})
				return err
			}))
			w := sqltest.LeaseFeed(t, s, run)
			plan, err := s.FeedEditorialPlan(ctx, w)
			sqltest.Require(t, err)
			if plan.ReaderContext == nil || plan.ReaderContext.MemoryVersion == "" || len(plan.ReaderContext.Items) != 1 || plan.ReaderContext.Items[0].Kind != "memory" {
				t.Fatalf("missing memory: %+v", plan)
			}
			draft := feeddata.Draft{Title: "A useful explanation", Body: "Specific useful material", Why: "A relevant topic"}
			sqltest.SaveScopedEditorialCheckpoint(t, s, w, plan, map[string]any{"stories": []any{map[string]any{
				"draft": draft, "assignment": map[string]any{"relevantContextIds": []string{plan.ReaderContext.Items[0].ID}},
			}}})
			if changed {
				memory = "No fiction content"
			}
			sqltest.Require(t, s.Finish(ctx, w, `{"drafts":[{"title":"A useful explanation","body":"Specific useful material","why":"A relevant topic"}]}`, ""))
			var posts int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, w.ID).Scan(&posts))
			want := 1
			if changed {
				want = 0
			}
			if posts != want {
				t.Fatalf("posts=%d want=%d", posts, want)
			}
		})
	}
}
