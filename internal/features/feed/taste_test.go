package feed

import (
	"fmt"
	"math"
	"testing"
	"time"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func TestTasteKeepsTopicNamesButRejectsPrivateLabelsAndCopiedAngles(t *testing.T) {
	input := feeddata.TasteInput{Observations: []feeddata.TasteObservation{{ID: "chat:request:0", Kind: "user", Text: "想看特朗普新闻和 AI大模型新闻，重点讲模型评测方法。"}, {ID: "chat:assistant", Kind: "assistant", Text: "这是我的推测"}}}
	base := feeddata.TasteNote{Subject: "特朗普新闻", Angle: "关键政策变化", Stance: "more", Scope: "subject", EvidenceIDs: []string{"chat:request:0"}}
	if len(input.ValidatedNotes([]feeddata.TasteNote{base})) != 1 {
		t.Fatal("rejected exact public topic")
	}
	for _, mutate := range []func(*feeddata.TasteNote){func(n *feeddata.TasteNote) { n.EvidenceIDs = []string{"chat:request"} }, func(n *feeddata.TasteNote) { n.EvidenceIDs = []string{"chat:assistant"} }, func(n *feeddata.TasteNote) { n.Subject = "我的手机号 12345678901" }, func(n *feeddata.TasteNote) { n.Angle = "模型评测方法" }} {
		n := base
		mutate(&n)
		if len(input.ValidatedNotes([]feeddata.TasteNote{n})) != 0 {
			t.Fatal("accepted", n)
		}
	}
}

func TestTasteWeightsAndHalfLife(t *testing.T) {
	now := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		kind, verdict, stance string
		want                  float64
	}{
		{"reaction", "love", "more", 2}, {"reaction", "like", "more", 1},
		{"share", "shared", "more", 1.5}, {"reaction", "dislike", "less", -2},
		{"discussion", "", "more", 1}, {"discussion", "", "less", -1},
		{"user", "", "more", 0},
	} {
		n := feeddata.TasteNote{Subject: "湿地", Stance: tc.stance, EvidenceIDs: []string{"e"}}
		s := feeddata.TasteSnapshot{Result: []feeddata.TasteNote{n, n}, Input: feeddata.TasteInput{Observations: []feeddata.TasteObservation{
			{ID: "e", PostID: "p", Kind: tc.kind, Verdict: tc.verdict, At: now},
			{ID: "neutral", PostID: "p", Kind: "discussion", At: now},
			{ID: "unrelated", PostID: "q", Kind: "reaction", Verdict: "love", At: now},
		}}}
		for _, days := range []int{-1, 0, 30, 60} {
			got, _ := tasteScore(n.Subject, s, now.AddDate(0, 0, days))
			if got != tc.want*math.Exp2(-float64(max(0, days))/30) {
				t.Fatal(tc, days, got)
			}
		}
	}
}

func TestTasteSubjectTotalsAndFrozenStrength(t *testing.T) {
	now := time.Now()
	s := feeddata.TasteSnapshot{Cached: true, Result: []feeddata.TasteNote{
		{Subject: "湿地", Stance: "more", EvidenceIDs: []string{"single"}, Strength: "strong"},
		{Subject: "航天", Stance: "more"},
		{Subject: "阅读", Stance: "more", EvidenceIDs: []string{"book"}},
	}}
	s.Input.Observations = []feeddata.TasteObservation{
		{ID: "single", Kind: "reaction", PostID: "p", Verdict: "like", At: now},
		{ID: "book", Kind: "reaction", PostID: "b", Verdict: "love", At: now},
	}
	for i := 0; i < 6; i++ {
		id := fmt.Sprint(i)
		s.Input.Observations = append(s.Input.Observations, feeddata.TasteObservation{ID: id, Kind: "reaction", PostID: id, Verdict: "like", At: now})
		s.Result[1].EvidenceIDs = append(s.Result[1].EvidenceIDs, id)
	}
	s.Posts = []feeddata.TastePost{{PostID: "p", Coverage: feeddata.Coverage{Title: "候鸟到访", PublishedAt: now}}}
	plan := feeddata.Plan{Edition: &feeddata.Edition{At: now}, Coverage: []feeddata.Coverage{s.Posts[0].Coverage}}
	PrepareTaste(&plan, s)
	for i, want := range []string{"strong", "medium", "weak"} {
		if n := plan.TasteNotes[i]; n.Strength != want || n.EvidenceIDs != nil {
			t.Fatal(n)
		}
	}
	if plan.TasteNotes[0].Subject != "航天" || plan.Coverage[0].Topic != "湿地" || len(s.Result[1].EvidenceIDs) != 6 {
		t.Fatal(plan)
	}
	plan.Edition.At = now.Add(30 * 24 * time.Hour)
	PrepareTaste(&plan, s)
	if plan.TasteNotes[0].Strength != "medium" || plan.TasteNotes[1].Strength != "weak" {
		t.Fatal("stale cached weight", plan.TasteNotes)
	}
	for score, want := range map[float64]string{-4: "weak", 1.749: "weak", 1.75: "medium", 3.999: "medium", 4: "strong"} {
		if tasteStrength(score) != want {
			t.Fatal(score, want)
		}
	}
}

func TestTasteReadStreakOnlyReducesWeight(t *testing.T) {
	now := time.Now()
	s := feeddata.TasteSnapshot{Result: []feeddata.TasteNote{{Subject: "航天", Stance: "more", EvidenceIDs: []string{"e"}}},
		Input: feeddata.TasteInput{Observations: []feeddata.TasteObservation{
			{ID: "e", PostID: "old", Kind: "reaction", Verdict: "love", At: now},
			{ID: "shared", PostID: "old", Kind: "share", Verdict: "shared", At: now.Add(-30 * 24 * time.Hour)},
		}}}
	check := func(want float64) {
		t.Helper()
		got, _ := tasteScore("航天", s, now)
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(2.75)
	s.Posts = append(s.Posts, feeddata.TastePost{Coverage: feeddata.Coverage{Title: "湿地"}, SeenAt: &now})
	for i := 1; i <= 8; i++ {
		s.Posts = append(s.Posts, feeddata.TastePost{PostID: fmt.Sprint(i), Coverage: feeddata.Coverage{Topic: "航天计划"}, SeenAt: &now})
		check(2.75 - 0.15*float64(min(i-1, 5)))
	}
	s.Posts[2].Engaged = true
	check(2.75)
	s.Posts[2].Engaged = false
	s.Posts[2].SeenAt = nil
	check(2.75)
}
