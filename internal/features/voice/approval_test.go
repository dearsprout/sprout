package voice

import (
	"context"
	"strings"
	"testing"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

func TestSpokenReplyCapturedOnceAndLast(t *testing.T) {
	f := &contextFixture{session: "s"}
	f.appendMessages(15)
	const rules = "captured-spoken-rule\n"
	ctx := promptdata.WithLookup(t.Context(), func(id string) (string, bool) {
		if id == "voice/spoken-reply" {
			return rules, true
		}
		return promptdata.Block(id), true
	})
	s := Service{Store: f, Documents: f, Summarize: func(_ context.Context, _ string) (string, error) { return "summary", nil }}
	snapshot, err := s.Prepare(ctx, contract.Session{SessionID: "s", CallID: "c"})
	if err != nil || snapshot.SpokenReply != rules || snapshot.RefreshSummary == nil {
		t.Fatal(err)
	}
	for _, v := range []string{snapshot.Instructions, snapshot.RefreshSummary(t.Context())} {
		if !strings.HasSuffix(v, rules) || strings.Count(v, rules) != 1 {
			t.Fatal("missing or repeated captured rule")
		}
	}
	const tail = "未完成，扣款失败，明天下午三点退回 328.70 元。"
	long := strings.Repeat("重复信息\n\n", 4000) + tail
	if got := spokenResult(long); len(got) >= len(long) || !strings.HasSuffix(got, tail) {
		t.Fatal("lost late facts")
	}
}
