package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"slices"
	"strings"
	"testing"
	"time"
)

type deskModel func(llm.Request) (llm.Message, error)

func (m deskModel) Complete(_ context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	msg, err := m(q)
	return llm.Response{Message: msg}, err
}

func deskService(model deskModel) *Service {
	return &Service{
		Named: func(context.Context, string) runagent.Agent {
			return runagent.Agent{ID: "feed", Model: runagent.Model{Ref: "fixture"}}
		},
		Entry:          runtimetest.New(model, nil).Run,
		RecoveryNotice: func(context.Context, retry.RetryClass) string { return "" },
	}
}

func TestEmptyReasonsAndFailurePriority(t *testing.T) {
	for err, want := range map[error]string{context.DeadlineExceeded: "model_timeout", context.Canceled: "cancelled", agent.ErrBudget: "budget_exhausted", &llm.HTTPError{StatusCode: 429}: "model_unavailable", &llm.ProviderError{}: "model_unavailable", &llm.ProtocolError{}: "model_error", errors.New("malformed"): "model_error"} {
		if got := failureCode(err); got != want || !modelFailure(got) {
			t.Fatal(got, want)
		}
		run := FeedGeneration{Stories: []FeedStory{{Reason: "no_new_story"}, {Reason: want}}}
		if run.emptyReason() != want {
			t.Fatal("model failure classified as content", want)
		}
	}
	if !feedAgentInfrastructureError(t.Context(), agentPersistenceError{job.ErrLease}) {
		t.Fatal("lost lease settled as content")
	}
	for _, tc := range []struct {
		state        readingState
		reason, want string
	}{
		{readingState{}, "no_new_story", "no_new_story"},
		{readingState{Searches: []searchReceipt{{Dropped: 1}, {Dropped: 2}}}, "window_empty", "window_empty"},
		{readingState{Searches: []searchReceipt{{Error: "search_error"}}}, "no_new_story", "search_error"},
		{readingState{Failures: []string{readFailure(publicweb.Page{HTTPStatus: 403}, nil)}}, "window_empty", "sources_unreadable"},
	} {
		s := FeedStory{}
		(&reading{state: tc.state}).conclude(&s, tc.reason)
		if s.Reason != tc.want || modelFailure(s.Reason) {
			t.Fatal(s, tc.want)
		}
	}
}
func TestWriterAuditAndMechanicalSanitization(t *testing.T) {
	const good = "https://press.example/archive"
	const unused = "https://press.example/other"
	const bad = "https://invented.example/never"
	date := "2010-05-01"
	u := FeedUnit{Title: "资料回顾", Category: "文化", Body: "[可见文字](" + bad + ") [原文](" + good + ") " + bad + "。", Why: "沿革", TimeSensitivity: "recent_90d", Sources: []FeedFiledSource{{URL: good, PublishedAt: &date}, {URL: bad}}}
	p := feeddata.Plan{Edition: &feeddata.Edition{ReadingDay: "2026-12-16"}, Coverage: []feeddata.Coverage{{Title: "往期", Summary: "往期报道", SourceURL: good}}}
	m := material{URLs: []string{good, unused}, Opened: []string{good, unused}}
	a := audit([]FeedUnit{u}, m, json.RawMessage(`{"findings":[{"sources":[{"url":"https://false.example/report"}]}]}`), p)[0]
	if !a.PrimaryMismatch || len(a.Reused) != 1 || !slices.Equal(a.Unused, []string{unused}) || !slices.Equal(a.Fabricated, []string{bad}) || !a.Dates[0].Old || a.Dates[1].Days != nil {
		t.Fatalf("%+v", a)
	}
	d, stripped, err := u.publish(m, time.Now())
	if err != nil || !stripped || strings.Contains(d.Body, bad) || !strings.Contains(d.Body, "可见文字") || len(d.Sources) != 1 || d.Sources[0].Published != date {
		t.Fatal(d, err)
	}
	d, stripped, err = u.publish(material{}, time.Now())
	if err != nil || !stripped || d.SourceURL != "" || len(d.Sources) > 0 || strings.Contains(d.Body, "http") {
		t.Fatal("all links fabricated", d, err)
	}
}
func TestBureauRecoveryKeepsDecisionAndSeatBudget(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	n := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		if len(q.Tools) != 1 || q.Tools[0].Name != "feed.finish_step" {
			t.Fatal("unexpected tools", q.Tools)
		}
		return llm.Assistant("", llm.ToolCall{ID: "decision", Name: "feed.finish_step", Arguments: `{"output":{"lookup":false}}`}), nil
	})
	for range 2 {
		s := FeedStory{}
		if err := r.gather(ctx, "fixture", feeddata.Plan{Instruction: "整理采访中关于搜索的段落"}, "bureau", 0, &s); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatal("reran completed decision", n)
	}
}
func TestPartialReportingAndBoundedRetries(t *testing.T) {
	run := FeedGeneration{Stories: make([]FeedStory, 3)}
	if err := run.parallel(t.Context(), func(i int, s *FeedStory) error {
		if i == 0 {
			return context.DeadlineExceeded
		}
		s.Report = encoded(i)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if run.Stories[0].Reason != "model_timeout" || run.Stories[1].Report == nil || run.Stories[2].Report == nil {
		t.Fatal(run)
	}
	totals := feedMetrics{}
	ctx := context.WithValue(t.Context(), feedMetricsKey{}, &totals)
	report := feedStepObserver(ctx, "test", "reporter")
	report(retry.StepObservation{ErrorKind: "timeout", Attempt: 1})
	report(retry.StepObservation{Attempt: 2})
	totals.items = totals.snapshot()
	end := totals.snapshot()[2]
	if end.InferenceCount != 2 || end.TimeoutCount != 1 || end.ErrorCount != 1 || end.FailedStages["reporter"] != 1 {
		t.Fatal(end)
	}
}
