package editorial

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// A model can repeat calls from the conversation even when the last request
// only advertises finish_step. Never dispatch them or lose the correction turn.
func TestPulseResearchCorrectsRepeatedBrowserCalls(t *testing.T) {
	var log bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&log, nil)))
	records := WorkRecords(ctx)
	ctx = context.WithValue(ctx, RecordsKey{}, records)
	turn, deliveries := 0, 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		turn++
		if len(q.Tools) == 1 && q.Tools[0].Name == "feed.finish_step" {
			deliveries++
			last := q.Messages[len(q.Messages)-1]
			if last.Role != "user" || last.Text() != promptdata.Block("feed/notes-delivery") {
				t.Fatal("delivery instruction missing from tail")
			}
			if deliveries == 2 {
				return llm.Assistant("", llm.ToolCall{ID: "submit", Name: "feed.finish_step", Arguments: `{"output":{"notes":"湿地观察记录"}}`}), nil
			}
		}
		var calls []llm.ToolCall
		for i := range 2 {
			c := llm.ToolCall{ID: fmt.Sprintf("%d-%d", turn, i), Name: "browser.open", Arguments: `{"url_id":"private-value"}`}
			if turn <= 3 {
				c.Name = "browser.search"
				c.Arguments = `{"primary_query":{"query":"湿地","language_code":"zh"},"time_sensitivity":"recent_90d"}`
			}
			calls = append(calls, c)
		}
		return llm.Assistant("", calls...), nil
	})
	r.Search = web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { return web.Response{}, nil })
	r.PublicReader = func(context.Context, string) (publicweb.Page, error) {
		t.Error("unobserved URL was read")
		return publicweb.Page{}, nil
	}
	var s FeedStory
	err := r.gather(ctx, "fixture", feeddata.Plan{}, feeddata.LanePulse, 0, &s)
	if err != nil || string(s.Report) != `{"notes":"湿地观察记录"}` || deliveries != 2 || turn != 6 {
		t.Fatalf("turns=%d deliveries=%d report=%s err=%v", turn, deliveries, s.Report, err)
	}
	cp, items, _, err := records.local.Load(ctx, "session/correspondent/research")
	if err != nil || !cp.Completed || cp.Corrections != 1 {
		t.Fatal("correction not persisted", err)
	}
	rejected := 0
	for _, it := range items {
		if it.Role == "tool" && it.ToolRound == 5 {
			if it.ToolOutcome != "not_dispatched" || !strings.Contains(it.Text(), "expected_single_tool_call") {
				t.Fatal(it.ToolOutcome, it.Text())
			}
			rejected++
		}
	}
	var entry struct{ Role, Stage, Reason, Submission string }
	var lines [][]byte
	for _, line := range bytes.Split(bytes.TrimSpace(log.Bytes()), []byte("\n")) {
		if !bytes.Contains(line, []byte(`"msg":"tool started"`)) && !bytes.Contains(line, []byte(`"msg":"tool finished"`)) {
			lines = append(lines, line)
		}
	}
	if len(lines) != 7 || strings.Count(log.String(), `"msg":"feed search"`) != 6 || strings.Contains(log.String(), "湿地") ||
		rejected != 2 || json.Unmarshal(lines[6], &entry) != nil || entry.Role != "correspondent" || entry.Stage != "research" ||
		!strings.Contains(entry.Reason, "expected_single_tool_call") || strings.Count(entry.Submission, "browser.open") != 2 || strings.Contains(log.String(), "private-value") {
		t.Fatal(rejected, log.String())
	}
}

func TestFeedSearchMarksFrozenSourcesAndLogsCounts(t *testing.T) {
	var log bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&log, nil)))
	ctx = context.WithValue(ctx, RecordsKey{}, WorkRecords(ctx))
	const primary = "https://press.co.uk/story"
	const citation = "https://docs.press.co.uk/paper?id=2"
	plan := feeddata.Plan{Coverage: []feeddata.Coverage{
		{SourceURL: primary, Sources: []feeddata.Source{{URL: "https://PRESS.co.uk/story?utm_source=old#top"}, {URL: citation}}},
		{SourceURL: "https://other.example/unobserved"},
	}}
	b, err := newReading(ctx, "reporter-0", plan)
	if err != nil || b.save(ctx) != nil {
		t.Fatal("failed to initialize reading", err)
	}
	b, err = newReading(ctx, "reporter-0", plan)
	if err != nil || len(b.state.Material.URLs) != 0 {
		t.Fatal("old citations granted read access", err)
	}
	results := []web.Result{{URL: primary}, {URL: citation}, {URL: "https://docs.press.co.uk/paper?id=3"}, {URL: "https://other.co.uk/new"}}
	counts := map[string]web.SourceCounts{"alpha": {Available: true, Results: 6, Selected: 4}, "beta": {}}
	search := &Service{Search: web.SearchFunc(func(_ context.Context, q web.Query) (web.Response, error) {
		if q.Query != "秘密" || q.Limit != 8 {
			t.Fatal("search arguments changed")
		}
		return web.Response{Results: results, Sources: counts}, nil
	})}
	call := tool.Call{ToolCall: llm.ToolCall{Arguments: `{"primary_query":{"query":"秘密","language_code":"zh"},"time_sensitivity":"recent_14d"}`}}
	raw, err := b.tools(ctx, search)[0].Run(ctx, call)
	var out struct {
		Results []searchHit `json:"results"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &out) != nil || len(out.Results) != 4 ||
		strings.Count(raw, `"previously_published":true`) != 2 || strings.Contains(raw, "alpha") {
		t.Fatal("unexpected search response", raw, err)
	}
	for i, h := range out.Results {
		if h.PreviouslyPublished != (i < 2) || h.URL != results[i].URL || h.URLID != web.SourceID(h.URL) ||
			!b.state.Material.has(h.URL) || results[i].URLID != "" {
			t.Fatal("bad result projection", i, h)
		}
	}
	var entry struct {
		Level   string
		Chars   int    `json:"query_chars"`
		Band    string `json:"time_sensitivity"`
		Domains int    `json:"distinct_domains"`
		Sources map[string]web.SourceCounts
	}
	if json.Unmarshal(log.Bytes(), &entry) != nil || entry.Level != "INFO" || entry.Chars != 2 || entry.Band != "recent_14d" ||
		entry.Domains != 2 || len(entry.Sources) != 2 || entry.Sources["alpha"] != counts["alpha"] || entry.Sources["beta"].Available ||
		strings.Contains(log.String(), "秘密") || strings.Contains(log.String(), ".co.uk") {
		t.Fatal("unsafe or missing diagnostics", log.String())
	}
	log.Reset()
	search.Search = web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
		return web.Response{Sources: map[string]web.SourceCounts{"beta": {}}}, fmt.Errorf("private-error")
	})
	raw, err = b.tools(ctx, search)[0].Run(ctx, call)
	if err != nil || raw != `{"error":"search_error"}` || !strings.Contains(log.String(), `"beta":{"available":false,"results":0,"selected":0}`) ||
		strings.Contains(log.String(), "private-error") || strings.Contains(log.String(), "秘密") || strings.Count(log.String(), "\n") != 1 {
		t.Fatal("unsafe or missing failure diagnostics", log.String(), raw, err)
	}
}

func TestPulseCoverageOnBothSeats(t *testing.T) {
	at := time.Date(2026, 12, 21, 1, 0, 0, 0, time.FixedZone("east", 8*3600))
	const first = "https://press.example/one"
	const second = "https://press.example/two?id=2"
	plan := feeddata.Plan{Edition: &feeddata.Edition{At: at}, TasteNotes: []feeddata.TasteNote{{Subject: "芯片"}, {Subject: "芯片出口管制"}, {Subject: "湿地", Strength: "weak"}},
		PulseFacts: &feeddata.PulseFacts{Published24h: 4, RecentMisses: []feeddata.PulseMiss{{Topic: "珊瑚", Reason: "window_empty", At: at.Add(-time.Hour)}}},
		Coverage: []feeddata.Coverage{
			{Topic: "芯片出口管制消息", Category: "半导体政策", SourceURL: first, Body: "全文", PublishedAt: at},
			{Category: "芯片出口管制", SourceURL: first + "?utm_source=other", PublishedAt: at.Add(-2 * time.Hour)},
			{Title: "芯片出口管制细则", Category: "出口管制", SourceURL: "https://press.example/two", Sources: []feeddata.Source{{URL: second}}, PublishedAt: at.Add(-24 * time.Hour)},
			{Category: "出口管制", Topic: "芯片出口管制", SourceURL: "https://press.example/old", Body: "旧文", PublishedAt: at.Add(-24*time.Hour - time.Second)},
			{Category: "湿地", PublishedAt: at.Add(-time.Hour)},
		}}
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	turn := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		turn++
		var input struct {
			*feeddata.PulseFacts
			Feed   feeddata.Plan
			Recent []feeddata.Coverage
		}
		if err := json.Unmarshal([]byte(q.Messages[0].Text()), &input); err != nil {
			t.Fatal(err)
		}
		recent, body, answer := input.Feed.Coverage, "", `{"output":{"beat":"web","interest":"湿地","reason":"新方向"}}`
		facts := input.Feed.PulseFacts
		if turn == 2 {
			facts = input.PulseFacts
			recent, body, answer = input.Recent, "全文", `{"output":{"reason":"no_new_story"}}`
		}
		if facts == nil || facts.Published24h != 4 || len(facts.RecentMisses) != 1 ||
			facts.RecentMisses[0].Topic != "珊瑚" || facts.RecentMisses[0].Reason != "window_empty" || !facts.RecentMisses[0].At.Equal(at.Add(-time.Hour)) {
			t.Fatalf("turn %d facts: %+v", turn, facts)
		}
		if len(recent) != 5 || recent[0].Topic != "芯片出口管制" || recent[0].TopicCount24h != 3 ||
			!slices.Equal(recent[0].TopicPrimaryURLs24h, []string{first, second}) || recent[0].Body != body ||
			recent[1].TopicCount24h != 0 || recent[3].Body != "" || recent[4].TopicCount24h != 1 {
			t.Fatal(turn, recent)
		}
		return llm.Assistant("", llm.ToolCall{ID: fmt.Sprint(turn), Name: "feed.finish_step", Arguments: answer}), nil
	})
	stories, err := r.assign(ctx, "fixture", plan, feeddata.LanePulse)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	err = r.gather(ctx, "fixture", plan, feeddata.LanePulse, 0, &stories[0])
	if err != nil || turn != 2 || stories[0].Reason != "no_new_story" || plan.Coverage[0].TopicCount24h != 0 || plan.Coverage[0].Body != "全文" {
		t.Fatal(turn, stories, err)
	}
}

func TestBureauResearchDeliversNotesWithoutDraft(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	turn := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		turn++
		for _, m := range q.Messages {
			if strings.Contains(m.Text(), "draft_file") {
				t.Fatal("unassigned draft in commission or research")
			}
		}
		for _, tool := range q.Tools {
			if tool.Name == "feed.finish_step" && (strings.Contains(string(tool.Parameters), "path") || strings.Contains(string(tool.Parameters), `"topic"`)) {
				t.Fatal("unassigned file or topic submission advertised")
			}
		}
		c := llm.ToolCall{ID: fmt.Sprint(turn), Name: "feed.finish_step"}
		switch turn {
		case 1:
			c.Arguments = `{"output":{"lookup":true}}`
		case 2, 3, 4:
			c.Name = "browser.search"
			c.Arguments = `{"primary_query":{"query":"湿地","language_code":"zh"},"time_sensitivity":"recent_90d"}`
		case 5:
			if len(q.Tools) != 1 || q.Tools[0].Name != c.Name || q.Messages[len(q.Messages)-1].Text() != promptdata.Block("feed/notes-delivery") {
				t.Fatal("missing notes delivery in remaining bureau budget")
			}
			c.Arguments = `{"output":{"notes":"湿地观察记录"}}`
		default:
			t.Fatal("budget or replay", turn)
		}
		return llm.Assistant("", c), nil
	})
	r.Search = web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { return web.Response{}, nil })
	for range 2 {
		var s FeedStory
		if err := r.gather(ctx, "fixture", feeddata.Plan{Instruction: "查证湿地记录"}, "bureau", 0, &s); err != nil || turn != 5 || string(s.Report) != `{"notes":"湿地观察记录"}` {
			t.Fatal(err, turn, string(s.Report))
		}
	}
}

func TestResearchSubmissionShape(t *testing.T) {
	for args, valid := range map[string]bool{
		`{"output":{"reason":"window_empty"}}`:             true,
		`{"output":{"reason":"no_new_story"}}`:             true,
		`{"output":{"notes":"核实结果"}}`:                      true,
		`{"path":"/feed/correspondent/draft.json"}`:        false,
		`{"output":{"notes":" "}}`:                         false,
		`{"output":{"notes":["a"]}}`:                       false,
		`{"output":{"notes":"a","reason":"window_empty"}}`: false,
		`{"output":{"reason":"unknown"}}`:                  false,
	} {
		v := runagent.Item{Message: llm.Assistant("", llm.ToolCall{Name: "feed.finish_step", Arguments: args})}
		for _, pulse := range []bool{false, true} {
			if _, err := submitNotes(v, pulse); (err == nil) != valid {
				t.Errorf("submission %s: %v", args, err)
			}
		}
	}
}

func TestOnlyCorrespondentCanChangeTopic(t *testing.T) {
	for _, topic := range []any{strings.Repeat("字", 240), strings.Repeat("字", 241), " ", nil, 1} {
		args := FeedEncode(map[string]any{"output": map[string]any{"notes": "核实结果", "topic": topic}})
		v := runagent.Item{Message: llm.Assistant("", llm.ToolCall{Name: "feed.finish_step", Arguments: args})}
		if _, err := submitNotes(v, true); (err == nil) != (topic == strings.Repeat("字", 240)) {
			t.Errorf("Pulse topic %v: %v", topic, err)
		}
		if _, err := submitNotes(v, false); err == nil {
			t.Fatal("Bureau accepted topic")
		}
	}
}

func TestResearchRejectionLogsOnlyBoundedShape(t *testing.T) {
	var log bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&log, nil)))
	ctx = context.WithValue(ctx, RecordsKey{}, WorkRecords(ctx))
	const secret = "private-canary"
	turn := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		turn++
		bad := llm.ToolCall{ID: secret, Name: "feed.finish_step", Arguments: `{"output":{"notes":{"private-canary":"private-canary"}}}`}
		if turn == 1 {
			return llm.Assistant(secret, bad), nil
		}
		calls := []llm.ToolCall{{ID: "other", Name: secret, Arguments: "{}"}}
		for i := range 12 {
			bad.ID = fmt.Sprint(i)
			calls = append(calls, bad)
		}
		return llm.Assistant("", calls...), nil
	})
	if err := r.gather(ctx, "fixture", feeddata.Plan{}, feeddata.LanePulse, 0, &FeedStory{}); err == nil || turn != 2 {
		t.Fatal("missing bounded rejection", err, turn)
	}
	if strings.Contains(log.String(), secret) {
		t.Fatal("model-controlled values leaked into log")
	}
	var first, second struct{ Reason, Submission string }
	dec := json.NewDecoder(&log)
	if dec.Decode(&first) != nil || dec.Decode(&second) != nil || !strings.Contains(first.Reason, "output.notes") ||
		!strings.Contains(first.Submission, "output.notes") || len(second.Submission) > 192 || !strings.HasSuffix(second.Submission, "...") {
		t.Fatal(first, second)
	}
}
