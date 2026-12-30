package assistant

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func browserCheckpoint(observed bool) runFixture {
	cp := runFixture{Version: 1, System: "browser fixture", Messages: []runagent.Item{runagent.Text("user", "Read the public page")}}
	if observed {
		cp.Rounds = 1
		cp.Messages = append(cp.Messages,
			runagent.Assistant("", []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "observation", Name: "browser.observe"}, Step: 1}}...),
			runagent.ToolResult("observation", 1, toolresult.ToolCompleted, `{"page":{"url":"https://example.test","text":"VERIFIED"}}`))
	}
	return cp
}

func browserWork(t *testing.T, cp runFixture) workdata.Work {
	t.Helper()
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	return workdata.Work{Submission: workdata.Submission{ID: "browser", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser, DelegationRecipientID: "parent"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(raw)}}
}

func TestBrowserReportCompletionProtocol(t *testing.T) {
	completed := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"completed","summary":"Verified https://example.test"}`, ID: "report", Name: "browser.report"}}
	blocked := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"blocked","reason":"site_error","summary":"PRIVATE-BLOCKAGE"}`, ID: "blocked", Name: "browser.report"}}
	input := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"needs_input","reason":"sign_in","summary":"PRIVATE-SIGN-IN"}`, ID: "input", Name: "browser.report"}}
	captcha := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"needs_input","reason":"captcha","summary":"请接管当前验证页面完成验证码后交回控制"}`, ID: "captcha", Name: "browser.report"}}
	for _, tc := range []struct {
		name                string
		observed, exhausted bool
		replies             [][]rttool.Call
		want                string
	}{
		{"completed", true, false, [][]rttool.Call{{completed}}, browserreportdata.Completed},
		{"needs input", false, false, [][]rttool.Call{{input}}, browserreportdata.NeedsInput},
		{"captcha requests user control", true, false, [][]rttool.Call{{captcha}}, browserreportdata.NeedsInput},
		{"plain text needs report", false, false, [][]rttool.Call{nil, {blocked}}, browserreportdata.Blocked},
		{"no report cannot succeed", false, false, [][]rttool.Call{nil, nil, nil}, browserreportdata.Blocked},
		{"false success corrected", false, false, [][]rttool.Call{{completed}, {blocked}}, browserreportdata.Blocked},
		{"exhausted exploration has report only", false, true, [][]rttool.Call{{blocked}}, browserreportdata.Blocked},
		{"wrong tool corrected", true, true, [][]rttool.Call{{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "action", Name: "browser.observe"}}}, {completed}}, browserreportdata.Completed},
		{"extra actions are rejected", false, true, [][]rttool.Call{{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://example.test","action":"open"}`, ID: "action", Name: "browser.manage_windows"}}}, nil}, browserreportdata.Blocked},
		{"mixed batch never executes", true, false, [][]rttool.Call{{completed, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://example.test","action":"open"}`, ID: "action", Name: "browser.manage_windows"}}}, {blocked}}, browserreportdata.Blocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := &workStore{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					ToolChoice json.RawMessage `json:"tool_choice"`
					Tools      []struct{ Function struct{ Name string } }
					Messages   []struct{ Content json.RawMessage }
				}
				if err := decodeModelFixture(req.Body, &body); err != nil {
					t.Error(err)
				}
				if tc.exhausted || calls > 0 {
					if !strings.Contains(string(body.ToolChoice), `"browser.report"`) || len(body.Tools) != 1 || body.Tools[0].Function.Name != "browser.report" || (store.last.FinalAttempts < 1 || store.last.FinalAttempts > 2) || !store.last.Active {
						t.Errorf("report-only reservation/schema = %+v, %+v", body.Tools, store.last)
					}
				}
				if calls >= len(tc.replies) {
					t.Error("unbounded correction")
					http.Error(w, "excess", 400)
					return
				}
				reply := tc.replies[calls]
				calls++
				packageIndependentReply(w, reply)
			}))
			defer server.Close()
			cp := browserCheckpoint(tc.observed)
			if tc.exhausted {
				cp.Rounds = browserMaxRounds
			}
			r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
			if err := r.execute(t.Context(), browserWork(t, cp)); err != nil {
				t.Fatal(err)
			}
			report, err := browserreportdata.Parse(store.result)
			if err != nil || report.Status != tc.want || calls != len(tc.replies) || (store.failure == "") != (tc.want == browserreportdata.Completed) {
				t.Fatalf("calls=%d report=%s failure=%s err=%v", calls, store.result, store.failure, err)
			}
			if len(store.events) != 0 {
				t.Fatalf("private report leaked: %v", store.events)
			}
			for _, m := range store.last.Messages {
				if m.Role == "tool" && m.CallID() == "action" && m.ToolOutcome != toolresult.ToolNotDispatched {
					t.Fatal("unexpected browser action")
				}
			}
		})
	}
}

func TestBrowserReportRestoresWithoutModelOrActionReplay(t *testing.T) {
	cp := browserCheckpoint(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{"status":"completed","summary":"Verified"}`, ID: "report", Name: "browser.report"}}})
	}))
	defer server.Close()
	store := &delegationPublicationStore{finishErr: errors.New("finish interrupted")}
	r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	if err := r.execute(t.Context(), browserWork(t, cp)); err == nil {
		t.Fatal("expected interruption")
	}
	if store.last.BrowserReport == nil || len(store.last.Pending) != 0 {
		t.Fatal("report receipt not durable")
	}
	store.finishErr = nil
	r = newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	if err := r.execute(t.Context(), browserWork(t, store.last)); err != nil {
		t.Fatal(err)
	}
	if store.failure != "" || !strings.Contains(store.result, "Verified") {
		t.Fatal(store.result, store.failure)
	}

	r = newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp = browserCheckpoint(false)
	cp.Finalizing, cp.FinalAttempts = true, 2
	if err := r.execute(t.Context(), browserWork(t, cp)); err != nil {
		t.Fatal(err)
	}
	if store.failure == "" {
		t.Fatal("spent report budget restarted")
	}
}

func TestBrowserReportOnlyRetainsHostMode(t *testing.T) {
	for _, background := range []bool{false, true} {
		want, absent := "browser/foreground-task", "browser/background-task"
		if background {
			want, absent = absent, want
		}
		t.Run(want, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					Messages []struct {
						Role    string
						Content json.RawMessage
					}
				}
				if err := decodeModelFixture(req.Body, &body); err != nil {
					t.Error(err)
				}
				var system string
				for _, message := range body.Messages {
					if message.Role == "system" {
						_ = json.Unmarshal(message.Content, &system)
					}
				}
				if !strings.Contains(system, promptdata.Resolve(t.Context(), want)) || strings.Contains(system, promptdata.Resolve(t.Context(), absent)) {
					t.Error("report-only inference lost host mode or included the opposite policy")
				}
				calls++
				packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{"status":"blocked","reason":"site_error","summary":"No verifiable public source available"}`, ID: "report", Name: "browser.report"}}})
			}))
			defer server.Close()
			cp := browserCheckpoint(true)
			cp.Rounds = browserMaxRounds
			work := browserWork(t, cp)
			work.BackgroundSilent = background
			store := &workStore{}
			r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
			if err := r.execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("expected one bounded report call, got %d", calls)
			}
		})
	}
}

func TestBrowserUncertaintyCannotBecomeCompletedAndReachesParent(t *testing.T) {
	cp := browserCheckpoint(true)
	cp.Uncertain = []string{"payment click unknown"}
	v, _ := roles.ValidateReport(snapshot(cp), runagent.Assistant("", rttool.Call{ToolCall: llm.ToolCall{Name: "browser.report", Arguments: `{"status":"completed","summary":"paid"}`}}))
	if !v.Finalize || len(v.Structured) > 0 {
		t.Fatal("uncertainty reported as success")
	}
	r := missingBrowserReport(t.Context(), cp)
	if !strings.Contains(r.Summary, "结果尚未确认") {
		t.Fatal("uncertainty lost")
	}
	raw, _ := json.Marshal(r)
	handoff, err := delegationHandoff("check", []workdata.Work{{Work: job.Work[workdata.Resume]{State: "failed", Result: string(raw), Error: "budget exhausted"}}})
	if err != nil || !strings.Contains(handoff, "browser_error") || !strings.Contains(handoff, "budget exhausted") {
		t.Fatal(handoff, err)
	}
}

func TestBrowserReportReservedInferenceAndNewInputRecovery(t *testing.T) {
	cp := browserCheckpoint(false)
	cp.Finalizing, cp.FinalAttempts, cp.Active = true, 1, true
	store := &workStore{}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		if store.last.FinalAttempts != 1 {
			t.Error("resumed inference consumed another report allowance")
		}
		packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{"status":"blocked","summary":"Unavailable"}`, ID: "report", Name: "browser.report"}}})
	}))
	defer server.Close()
	r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	if err := r.execute(t.Context(), browserWork(t, cp)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || store.last.BrowserReport == nil {
		t.Fatal("reserved inference not recovered")
	}

	inputs := &targetedInputFixture{}
	inputs.arrived.Store(true)
	r = newTestRuntime(inputs, inference.Config{}, nil, nil, nil, nil)
	cp = store.last
	if err := r.applyWorkInputs(t.Context(), browserWork(t, cp), &cp); err != nil {
		t.Fatal(err)
	}
	if cp.BrowserReport != nil || cp.Finalizing || cp.FinalAttempts != 0 || cp.WorkInputSeq != 1 || remainingWorkModelRounds(browserWork(t, cp), cp) < 1 {
		t.Fatal("new input retained stale final report")
	}
}

func TestMissingBrowserReportRetainsPartialReadWithoutClaimingSuccess(t *testing.T) {
	cp := browserCheckpoint(true)
	cp.Messages[len(cp.Messages)-1].SetText(`{"page":{"url":"https://example.test/news","title":"News","text":"PARTIAL-READ"}}`)
	cp.Messages = append(cp.Messages, runagent.ToolResult("unmatched", 1, toolresult.ToolCompleted, `{"page":{"url":"https://bad.test","text":"UNMATCHED"}}`))
	report := missingBrowserReport(t.Context(), cp)
	if report.Status != browserreportdata.Blocked || !strings.Contains(report.Summary, "PARTIAL-READ") || strings.Contains(report.Summary, "UNMATCHED") {
		t.Fatal(report)
	}
	raw, _ := json.Marshal(report)
	if _, err := browserreportdata.Parse(string(raw)); err != nil {
		t.Fatal(err)
	}
	handoff, err := delegationHandoff("read news", []workdata.Work{{Work: job.Work[workdata.Resume]{State: "failed", Result: string(raw)}}})
	if err != nil || !strings.Contains(handoff, "PARTIAL-READ") {
		t.Fatal(handoff, err)
	}
	for _, m := range browserReportHistory(cp) {
		if len(m.Calls()) > 0 || m.Role == "tool" {
			t.Fatal("exploration history leaked")
		}
	}
}

func TestReportCorrectionKeepsMalformedArguments(t *testing.T) {
	cp := browserCheckpoint(true)
	cp.FinalAttempts = 2
	candidate := `{"status":"blocked","summary":"partial"}}`
	cp.Messages = append(cp.Messages, runagent.Assistant("", []rttool.Call{{ToolCall: llm.ToolCall{Arguments: candidate, ID: "bad", Name: "browser.report"}, Step: 9}}...), runagent.ToolResult("bad", 9, toolresult.ToolNotDispatched, `{"error":"invalid tool arguments JSON"}`))
	history := browserReportHistory(cp)
	var data struct {
		PreviousCalls []struct{ Arguments string } `json:"previousCalls"`
	}
	if err := json.Unmarshal([]byte(history[len(history)-1].Text()), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.PreviousCalls) != 1 || data.PreviousCalls[0].Arguments != candidate {
		t.Fatalf("lost repair candidate: %+v", data)
	}
}

func TestReportHistoryRetainsStopCauseAndErrorOrder(t *testing.T) {
	for _, tc := range []struct {
		rounds, attempts int
		exhausted        bool
	}{{16, 1, true}, {17, 2, true}, {5, 1, false}, {6, 2, false}} {
		cp := browserCheckpoint(true)
		cp.Rounds, cp.FinalAttempts = tc.rounds, tc.attempts
		cp.Messages = append(cp.Messages,
			runagent.Assistant("", []rttool.Call{{ToolCall: llm.ToolCall{ID: "missing", Name: "browser.observe"}, Step: 1}}...),
			runagent.ToolResult("missing", 1, toolresult.ToolNotDispatched, `{"error":"window not available"}`),
			runagent.Assistant("", []rttool.Call{{ToolCall: llm.ToolCall{ID: "opened", Name: "browser.manage_windows"}, Step: 2}}...),
			runagent.ToolResult("opened", 2, toolresult.ToolCompleted, `{"page":{"url":"https://example.com","text":"Real page"}}`))
		history := browserReportHistory(cp)
		var data struct {
			Exhausted    bool `json:"explorationRoundsExhausted"`
			Observations []struct {
				Round int    `json:"round"`
				Error string `json:"error"`
				URL   string `json:"url"`
			} `json:"observations"`
		}
		if err := json.Unmarshal([]byte(history[len(history)-1].Text()), &data); err != nil {
			t.Fatal(err)
		}
		if data.Exhausted != tc.exhausted {
			t.Fatalf("rounds=%d attempts=%d exhausted=%v", tc.rounds, tc.attempts, data.Exhausted)
		}
		if len(data.Observations) < 2 || data.Observations[0].Round != 2 || data.Observations[0].URL != "https://example.com" || data.Observations[1].Round != 1 || data.Observations[1].Error == "" {
			t.Fatalf("lost error recovery order: %+v", data)
		}
	}
}
