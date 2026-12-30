package assistant

import (
	"context"
	"encoding/json"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"testing"
)

func TestFeedMissingSearchStopsEmptyPickerAndPersistsReason(t *testing.T) {
	calls := 0
	r := readerContextRuntime(t, func(_, _ string) string { calls++; return `{"assignments":[]}` })
	r.search = nil
	cp := feeddata.Desk{Plan: json.RawMessage("{}")}
	run := editorial.FeedGeneration{Version: feeddata.DeskVersion}
	if err := r.Editorial().GenerateFeed(context.Background(), workdata.Work{}, &cp, feeddata.Plan{}, &run); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || run.TerminalReason != "search_unavailable" || cp.Publication != `{"drafts":[]}` {
		t.Fatal(calls, run, cp.Publication)
	}
	var saved editorial.FeedGeneration
	if err := json.Unmarshal(cp.Generation, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.TerminalReason != "search_unavailable" {
		t.Fatal(saved)
	}
}
