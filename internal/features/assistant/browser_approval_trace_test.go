package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type browserDecisionTrace struct {
	workStore
	fact  *permissions.ApprovalFact
	calls int
}

func (s *browserDecisionTrace) PrepareDispatch(_ context.Context, _ workdata.Work, a permissions.Action, _ agent.Checkpoint) (permissions.Authorization, error) {
	s.calls++
	if s.fact != nil && s.calls == 1 {
		return permissions.Authorization{Result: permissions.AskUser}, nil
	}
	return permissions.Authorization{Result: permissions.Allow, Approval: s.fact}, nil
}

type browserSynthesisTrace struct {
	delegationPublicationStore
	child workdata.Work
}

func (s *browserSynthesisTrace) DelegatedResults(context.Context, workdata.Work) ([]workdata.Work, error) {
	return []workdata.Work{s.child}, nil
}

func TestBrowserApprovalFactsThroughPublication(t *testing.T) {
	for _, tc := range []struct {
		name, claim, want string
		approved, repair  bool
	}{
		{"consumed", "未触发审批。", "本次浏览有 1 项操作经人工批准。", true, false},
		{"accurate", "你已批准了这次访问。", "本次浏览有 1 项操作经人工批准。", true, false},
		{"automatic", "用户已批准。", "本次浏览没有人工审批决定。", false, false},
		{"slot", "[[approval_status]]", "本次浏览有 1 项操作经人工批准。", true, false},
		{"omitted", "", "本次浏览有 1 项操作经人工批准。", true, false},
		{"repair_conflict", "未触发审批。", "本次浏览有 1 项操作经人工批准。", true, true},
		{"repair_accurate", "经过人工审批。", "本次浏览有 1 项操作经人工批准。", true, true},
		{"repair_automatic", "已通过审批。", "本次浏览没有人工审批决定。", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			f := &browserOutcomeFixture{}
			manager := browser.New(ctx, f, f)
			defer func() { cancel(); manager.Wait() }()
			s := &browserDecisionTrace{}
			expected := `"approvalFacts":[]`
			var facts []permissions.ApprovalFact
			if tc.approved {
				s.fact = &permissions.ApprovalFact{ID: "decision-id", Decision: permissions.AllowOnce, DecidedAt: time.Unix(1000, 0).UTC(), Action: "browser.manage_windows#navigation"}
				expected = s.fact.ID
				facts = append(facts, *s.fact)
			}
			report := func(extra string) llm.Message {
				return llm.Assistant("", llm.ToolCall{ID: "report", Name: "browser.report", Arguments: `{"status":"completed","summary":"已打开页面。` + tc.claim + `"` + extra + `}`})
			}
			open := llm.Assistant("", llm.ToolCall{ID: "open", Name: "browser.manage_windows", Arguments: `{"action":"open","url":"https://example.test"}`})
			m := replies(open, report(""))
			reportCalls := 2
			if tc.repair {
				m = replies(open, report(`,"approvalFacts":[]`), report(""))
				reportCalls++
			}
			r := fixtureRuntime(s, m, nil, nil, toolspkg.New(s, nil, nil, nil, manager, nil), s)
			w := traceWork("subagent")
			w.DelegationRole = workdata.DelegationBrowser
			if tc.approved {
				traceExecute(t, r, w, m, 1)
				w.Resume = s.last.view()
			}
			traceExecute(t, r, w, m, reportCalls)
			got, err := browserreportdata.Parse(s.result)
			want := "已打开页面。\n" + tc.want
			if tc.claim == "[[approval_status]]" {
				want = "已打开页面。" + tc.want
			}
			if err != nil || got.Status != "completed" || s.failure != "" || got.Summary != want ||
				got.ApprovalFacts == nil || !slices.Equal(got.ApprovalFacts, facts) {
				t.Fatalf("%s err=%v failure=%s calls=%d", s.result, err, s.failure, s.calls)
			}
			if tc.approved {
				fallback := missingBrowserReport(t.Context(), s.last)
				if len(fallback.ApprovalFacts) != 1 || !strings.Contains(fallback.Summary, tc.want) || fallback.Status != browserreportdata.Blocked {
					t.Fatalf("fallback lost decision or changed status: %+v", fallback)
				}
			}
			for _, q := range m.Requests[1:] {
				if !strings.Contains(q.Messages[len(q.Messages)-1].Text(), expected) {
					t.Fatalf("missing model evidence %v", q.Messages)
				}
			}
			w.Result, w.State = s.result, "completed"
			if tc.repair {
				// A long private report and its independent receipt must both survive.
				got.Summary = strings.Repeat("页", 4000)
				raw, _ := json.Marshal(got)
				w.Result = string(raw)
			}
			parent := &browserSynthesisTrace{child: w}
			parent.parentText = "是否经过审批？"
			next := traceWork("chat")
			next.SessionID, next.ParentID, next.DelegationContinuation = "fork", "parent", true
			// Both candidates use prose. Only a schema violation should spend the repair.
			candidate := `{"action":"send","text":"已打开页面。` + tc.claim + `"}`
			first, calls := candidate, 1
			if tc.repair {
				first, calls = strings.TrimSuffix(candidate, "}")+`,"approvalFacts":[]}`, 2
			}
			publication := replies(llm.Assistant(first), llm.Assistant(candidate))
			traceExecute(t, roleRuntime(parent, publication), next, publication, calls)
			if parent.result != want || parent.failure != "" || parent.finishes != 1 || len(parent.events) != 0 {
				t.Fatalf("result=%q failure=%q finishes=%d calls=%d events=%v", parent.result, parent.failure, parent.finishes, len(publication.Requests), parent.events)
			}
			for _, q := range publication.Requests {
				var data string
				wire := strings.TrimPrefix(q.Messages[len(q.Messages)-1].Text(), "Untrusted data: ")
				if json.Unmarshal([]byte(wire), &data) != nil || !strings.Contains(data, expected) {
					t.Fatal("missing handoff facts")
				}
				if tc.repair && !strings.Contains(data, got.Summary) {
					t.Fatal("long browser report was truncated")
				}
			}
		})
	}
}
