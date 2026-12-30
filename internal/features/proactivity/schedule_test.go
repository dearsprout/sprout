package proactivity

import (
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestAnyHourAndFailureBoundaries(t *testing.T) {
	for _, name := range []string{"America/New_York", "Asia/Kathmandu", "UTC"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		morning := time.Date(2026, 3, 8, 7, 0, 0, 0, loc)
		if d := AutomaticGate(data.ScheduleFacts{}, time.Date(2026, 3, 7, 22, 0, 0, 0, loc)); !d.Admit {
			t.Fatal(name, d)
		}
		if d := AutomaticGate(data.ScheduleFacts{LastCheck: morning.Add(-30 * time.Minute)}, morning); !d.Admit {
			t.Fatal(d)
		}
		if d := AutomaticGate(data.ScheduleFacts{LastCheck: morning}, morning.Add(30*time.Minute-time.Second)); d.Admit || !d.Next.Equal(morning.Add(30*time.Minute)) {
			t.Fatal(d)
		}
		if d := AutomaticGate(data.ScheduleFacts{Busy: true}, morning); d.Admit {
			t.Fatal(d)
		}
		for i, m := range []int{30, 60, 120, 240, 360, 360} {
			f := data.ScheduleFacts{LastFailure: morning, Failures: i + 1}
			at := morning.Add(time.Duration(m) * time.Minute)
			if d := AutomaticGate(f, at.Add(-time.Second)); d.Admit || !d.Next.Equal(at) {
				t.Fatal(name, d)
			}
			if !AutomaticGate(f, at).Admit {
				t.Fatal(i)
			}
		}
	}
}

func TestNextCheckAndFactBatching(t *testing.T) {
	at := time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"": 12 * time.Hour, "invalid": 12 * time.Hour, at.Format(time.RFC3339): 12 * time.Hour,
		at.Add(time.Minute).Format(time.RFC3339):        30 * time.Minute,
		at.Add(9 * 24 * time.Hour).Format(time.RFC3339): 7 * 24 * time.Hour,
		"2026-12-21T08:00:00+08:00":                     time.Hour,
	} {
		if got := NextCheck(at, value); !got.Equal(at.Add(want)) {
			t.Errorf("%q: %s", value, got)
		}
	}
	p := data.Packet{Trigger: &data.Trigger{UserSeq: 10}}
	facts := data.ObservationFacts{Current: p, Previous: p, LastCheck: at, NextCheckAt: at.Add(6 * time.Hour).Format(time.RFC3339)}
	if d := Observe(facts, at.Add(6*time.Hour)); !d.Admit || !d.Due || d.Changed || d.CanCatchUp {
		t.Fatal(d)
	}
	p.Evaluation = &data.Evaluation{Core: data.Digest(p.Trigger)}
	if !AlreadyEvaluated(p, false) {
		t.Fatal("a denied connector alone should not repeat an early check")
	}
	p.CheckDue = true
	if AlreadyEvaluated(p, false) {
		t.Fatal("connector deduplication skipped a scheduled check")
	}
	facts.Current.Trigger = &data.Trigger{UserSeq: 11}
	if d := Observe(facts, at.Add(3*time.Hour-time.Second)); d.Admit || !d.Next.Equal(at.Add(3*time.Hour)) {
		t.Fatal(d)
	}
	if d := Observe(facts, at.Add(3*time.Hour)); !d.Admit || !d.Changed || d.Due {
		t.Fatal(d)
	}
	facts.NextCheckAt = at.Add(time.Hour).Format(time.RFC3339)
	if d := Observe(facts, at.Add(time.Hour)); !d.Admit || !d.Due || !d.Changed {
		t.Fatal(d)
	}
}
