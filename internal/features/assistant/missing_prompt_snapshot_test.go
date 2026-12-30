package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"strings"
	"testing"
)

type round38MissingSnapshotStore struct {
	Store
	reads, pins int
}

func (s *round38MissingSnapshotStore) WorkPrompts(context.Context, string, string) (json.RawMessage, error) {
	s.reads++
	return nil, nil
}
func (s *round38MissingSnapshotStore) PinWorkPrompts(context.Context, workdata.Work, json.RawMessage) (json.RawMessage, error) {
	s.pins++
	panic("historical work must never acquire a newly fabricated prompt snapshot")
}

func TestRound38IndependentMissingSnapshotFailsBeforeModelAndRepin(t *testing.T) {
	calls := 0
	r := readerContextRuntime(t, func(string, string) string { calls++; return "must not execute" })
	s := &round38MissingSnapshotStore{Store: r.store}
	r.store = s
	for _, kind := range []string{"chat", "research", "feed", "feed_wire", "proactivity", "subagent"} {
		t.Run(kind, func(t *testing.T) {
			err := r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "old", SessionID: "session", Kind: kind}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(json.RawMessage(`{"version":1,"system":"old"}`))}})
			if err == nil || !strings.Contains(err.Error(), "no prompt snapshot") {
				t.Fatalf("old work bypassed snapshot admission: %v", err)
			}
		})
	}
	if calls != 0 || s.pins != 0 || s.reads != 6 {
		t.Fatalf("calls=%d pins=%d reads=%d", calls, s.pins, s.reads)
	}
}
