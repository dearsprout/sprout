package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

type quotaFeedStore struct{ workStore }

func (*quotaFeedStore) FeedEditorialPlan(context.Context, workdata.Work) (feeddata.Plan, error) {
	return feeddata.Plan{Trigger: feeddata.TriggerManual, Instruction: "写一篇短文"}, nil
}

func TestQuotaFailureSettlesWorkOnce(t *testing.T) {
	for _, kind := range []string{"chat", "subagent", "proactivity", "feed"} {
		t.Run(kind, func(t *testing.T) {
			work := traceWork(kind)
			store := &workStore{}
			var backend testRuntimeStore = store
			switch kind {
			case "feed":
				feed := &quotaFeedStore{}
				backend, store = feed, &feed.workStore
			case "proactivity":
				packet, _, _, w := proactivePipelineFixture()
				proactive := &proactivePipelineStore{packet: packet}
				backend, store, work = proactive, &proactive.workStore, w
			}
			script := &llmtest.Script{Replies: []llmtest.Reply{{Err: &llm.HTTPError{StatusCode: 429, ResponseSummary: "insufficient_quota, quota"}}}}
			traceExecute(t, roleRuntime(backend, script), work, script, 1)
			want := ""
			if kind == "chat" {
				want = "这次没能完成回复，请稍后重试。"
			}
			if store.result != want || store.failure != "quota_exhausted" {
				t.Fatalf("result=%q failure=%q", store.result, store.failure)
			}
			if kind == "feed" {
				var saved editorial.FeedGeneration
				if err := json.Unmarshal(store.last.Feed, &saved); err != nil || saved.TerminalReason != "quota_exhausted" ||
					len(saved.StageMetrics) == 0 || saved.StageMetrics[0].ErrorKind != "quota_exhausted" {
					t.Fatalf("desk=%s err=%v", store.last.Feed, err)
				}
			}
		})
	}
}

func TestLongRateLimitReportsTemporaryOutage(t *testing.T) {
	store := &workStore{}
	script := &llmtest.Script{Replies: []llmtest.Reply{{Err: &llm.HTTPError{StatusCode: 429, RetryAfter: time.Hour}}}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err := roleRuntime(store, script).execute(ctx, traceWork("chat"))
	if err != nil || store.failure != "retry_after_exceeded" || store.result != "模型服务暂时不可用，请稍后重试或切换模型。" {
		t.Fatal(err, store.failure, store.result)
	}
}
