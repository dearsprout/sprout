package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestSelectionExhaustionRespectsDecisionsAndLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selected []int
		want     []int
	}{
		{"no decision retains only lead", nil, []int{0}},
		{"declined", []int{}, nil},
		{"reordered", []int{7, 2, 0}, []int{7, 2, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
			candidates := make([]candidate, 9)
			for i := range candidates {
				candidates[i] = candidate{ID: i, Unit: FeedUnit{Title: fmt.Sprint(i), Category: "分类", Body: "内容", Why: "读者关注", TimeSensitivity: "recent_14d", Sources: []FeedFiledSource{}}}
			}
			n := 0
			r := deskService(func(_ llm.Request) (llm.Message, error) {
				n++
				c := llm.ToolCall{ID: fmt.Sprint(n), Name: "feed.finish_step", Arguments: `{"path":"/incorrect"}`}
				if n == 1 && tc.selected != nil {
					c.Name = "feed.write_file"
					c.Arguments = FeedEncode(map[string]string{"path": "/feed/editor/selection.json", "content": FeedEncode(FeedSelection{Selected: tc.selected, Flags: []FeedSelectionFlag{}})})
				}
				return llm.Assistant("", c), nil
			})
			for range 2 {
				got, err := r.editEdition(ctx, "fixture", feeddata.Plan{}, candidates)
				var ids []int
				for _, c := range got {
					ids = append(ids, c.ID)
				}
				if err != nil || !slices.Equal(ids, tc.want) {
					t.Fatal(ids, err)
				}
			}
			if n > 3 {
				t.Fatal("replayed selection or attempted unflagged repair", n)
			}
		})
	}
}

func TestWriterResumesWithFrozenStageAndChargesAttempts(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	n := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		c := llm.ToolCall{ID: fmt.Sprint(n), Name: "feed.finish_step", Arguments: `{"path":"/feed/writer-0/draft.json"}`}
		switch n {
		case 1:
			c.Arguments = `{"output":{"posts":[{"title":"初稿","category":"生态","body_md":"观察记录","why_did_i_see_this":"关注湿地","sources":[],"time_sensitivity":"recent_14d"}]}}`
		case 2:
			c.Name = "feed.update_draft"
			c.Arguments = `{"changes":{"media":["https://archive.example/pond.jpg"]}}`
		case 3:
			c.Arguments = `{"path":"/incorrect"}`
		case 4:
			if !slices.ContainsFunc(q.Messages, func(m llm.Message) bool { return strings.Contains(m.Text(), "retained_document") }) {
				t.Fatal("next stage missing latest artifact")
			}
			c.Name = "feed.update_draft"
			c.Arguments = `{"changes":{"body_md":"来源已修订"}}`
		case 5:
			c.Name = "feed.update_draft"
			c.Arguments = `{"changes":{"body_md":"反复修改"}}`
		case 6:
			c.Name = "feed.update_draft"
			c.Arguments = `{"changes":{"title":"最终标题"}}`
		case 7:
		default:
			t.Fatalf("replayed exhausted stage on call %d", n)
		}
		return llm.Assistant("", c), nil
	})
	plan := feeddata.Plan{Edition: &feeddata.Edition{ReadingDay: "2026-12-16"}}
	for range 2 {
		s := FeedStory{}
		if err := r.writeStory(ctx, "fixture", plan, feeddata.LaneEdition, 0, &s); err != nil {
			t.Fatal(err)
		}
		if n != 7 || len(s.Units) != 1 || s.Units[0].Title != "最终标题" || s.Units[0].Body != "来源已修订" || len(s.Units[0].Media) != 1 {
			t.Fatal(n, s)
		}
	}
	raw, err := WorkRecords(ctx).Load(ctx, "session/writer-0")
	var state struct{ Retained map[string]unitFile }
	if err != nil || json.Unmarshal(raw, &state) != nil || len(state.Retained) != 2 {
		t.Fatal(string(raw), err)
	}
	media := state.Retained["session/writer-0/media"]
	if len(media.Units) != 1 || media.Units[0].Body != "观察记录" || media.Units[0].Title != "初稿" {
		t.Fatal(media)
	}
}

func TestExhaustionRequiresValidArtifactAndLiveAuthority(t *testing.T) {
	for _, failure := range []error{agent.ErrBudget, context.Canceled, job.ErrLease, errors.Join(runagent.ErrReview, context.DeadlineExceeded), &runagent.PersistenceError{Cause: context.DeadlineExceeded}} {
		ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
		r := deskService(func(llm.Request) (llm.Message, error) { return llm.Message{}, failure })
		err := r.writeStory(ctx, "fixture", feeddata.Plan{}, feeddata.LaneEdition, 0, &FeedStory{})
		if !errors.Is(err, failure) {
			t.Fatalf("lost failure %v: %v", failure, err)
		}
		if failure != agent.ErrBudget {
			r.Entry = func(context.Context, *runagent.Agent, runagent.RunInput, runagent.EventSink) (runagent.RunResult, error) {
				return runagent.RunResult{}, failure
			}
			if _, err := r.editEdition(ctx, "fixture", feeddata.Plan{}, []candidate{{}}); !errors.Is(err, failure) {
				t.Fatalf("editor bypassed %v: %v", failure, err)
			}
		}
	}
}

func TestReportExplainsInvalidMediaAndRetainsWrittenFindings(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	n := 0
	const report = `{"findings":[{"synthesis":"记录","sources":[{"url":"https://archive.example/pond"}]}]}`
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		c := llm.ToolCall{ID: fmt.Sprint(n), Name: "feed.finish_step", Arguments: `{"path":"wrong"}`}
		if n == 1 {
			c.Arguments = `{"output":{"findings":[{"synthesis":"记录","sources":[{"url":"https://archive.example/pond"}],"media":[{"url":"x"}]}]}}`
		}
		if n == 2 {
			if !strings.Contains(q.Messages[len(q.Messages)-1].Text(), "findings[].media") {
				t.Fatal("missing media field feedback", q.Messages[len(q.Messages)-1].Text())
			}
			c.Name = "feed.write_file"
			c.Arguments = FeedEncode(map[string]string{"path": "/feed/reporter-0/report.json", "content": report})
		}
		return llm.Assistant("", c), nil
	})
	for range 2 {
		s := FeedStory{}
		if err := r.gather(ctx, "fixture", feeddata.Plan{}, feeddata.LaneEdition, 0, &s); err != nil || string(s.Report) != report || n != 3 {
			t.Fatal(n, string(s.Report), err)
		}
	}
}
