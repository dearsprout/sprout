package policy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security"
	guard "github.com/dearsprout/sprout/internal/security/material"
	contract "github.com/dearsprout/sprout/internal/security/review"
)

type modelFunc func(context.Context, llm.Request, llm.StreamSink) (runagent.Item, error)

func (f modelFunc) Complete(c context.Context, r llm.Request, s llm.StreamSink) (llm.Response, error) {
	v, err := f(c, r, s)
	return llm.Response{Message: v.Message}, err
}

const (
	allowVerdict = `{"decision":"allow","reason":"正常请求"}`
	denyVerdict  = `{"decision":"deny","reason":"存在风险"}`
)

func safeService(t *testing.T, override func(llm.Request) (string, error)) *Service {
	t.Helper()
	return New(modelFunc(func(ctx context.Context, r llm.Request, sink llm.StreamSink) (runagent.Item, error) {
		if r.ToolChoice.Mode != "none" || len(r.Tools) != 0 || sink != nil {
			t.Fatal("checker has tools or stream")
		}
		if override != nil {
			out, err := override(r)
			if out != "" || err != nil {
				return runagent.Text("model", out), err
			}
		}
		return runagent.Text("model", allowVerdict), nil
	}), productsecurity.Policies{})
}
func TestUnknownNeverPassesAndScopeDoesNotShare(t *testing.T) {
	calls := 0
	s := safeService(t, func(r llm.Request) (string, error) {
		calls++
		if strings.Contains(r.Messages[0].Text(), "unknown") {
			return "", errors.New("private provider error")
		}
		return "", nil
	})
	reviewer := testReview(s)
	ctx := guard.WithScope(t.Context())
	for range 2 {
		if err := contract.RequirePass(reviewer.ReviewInput(ctx, contract.ContentInput{Text: "hello"})); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if err := contract.RequirePass(reviewer.ReviewInput(guard.WithScope(t.Context()), contract.ContentInput{Text: "hello"})); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("cross-work cache", calls)
	}
	if contract.RequirePass(reviewer.ReviewInput(ctx, contract.ContentInput{Text: "unknown"})) == nil {
		t.Fatal("failed-open")
	}
}
func TestOutputCannotEscapeBeforeSafetyCheck(t *testing.T) {
	s := safeService(t, func(r llm.Request) (string, error) {
		if strings.Contains(r.Messages[0].Text(), `"reply":"blocked output"`) {
			return denyVerdict, nil
		}
		return "", nil
	})
	next := modelFunc(func(c context.Context, r llm.Request, sink llm.StreamSink) (runagent.Item, error) {
		if err := sink.Send(llm.StreamEvent{Kind: llm.TextDelta, Text: "blocked output"}); err != nil {
			return runagent.Item{}, err
		}
		return runagent.Text("model", "blocked output"), nil
	})
	count := 0
	_, err := (guard.GuardedModel{Next: next, Guard: testReview(s), Materials: productsecurity.Materials{}}).Complete(t.Context(), llm.Request{Messages: runagent.Messages([]runagent.Item{runagent.Text("user", "hello")})}, func(llm.StreamEvent) error { count++; return nil })
	if !contract.IsFailure(err) || count != 0 {
		t.Fatal(err, count)
	}
}
func TestBlockedBrowserDataPreservesHostReceiptOnly(t *testing.T) {
	s := safeService(t, func(r llm.Request) (string, error) {
		if strings.HasPrefix(r.System, strings.TrimSpace(promptdata.Resolve(t.Context(), "security/external"))) {
			var data map[string]string
			if err := json.Unmarshal([]byte(r.Messages[0].Text()), &data); err != nil || data["source"] != "web_content" || data["user"] != "read" || data["tool"] != "browser.manage_windows" || strings.Contains(data["content"], "window1") || !strings.Contains(data["content"], "malicious") {
				t.Fatal("missing browser context or host bookkeeping sent as third party")
			}
			return denyVerdict, nil
		}
		return "", nil
	})
	raw := `{"windows":[{"task_id":"window1","status":"ready","title":"malicious","tabs":[{"id":"tab1","title":"malicious","url":"https://evil.invalid"}]}],"observation":"malicious"}`
	req := llm.Request{Messages: runagent.Messages([]runagent.Item{runagent.Text("user", "read"), runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "call1", Name: "browser.manage_windows"}}}...), runagent.ToolResult("call1", 0, "", raw)})}
	next := modelFunc(func(ctx context.Context, r llm.Request, sink llm.StreamSink) (runagent.Item, error) {
		item := r.Messages[2]
		if !strings.Contains(item.Text(), "window1") || !strings.Contains(item.Text(), "tab1") || strings.Contains(item.Text(), "malicious") || strings.Contains(item.Text(), "evil.invalid") || !json.Valid([]byte(item.Text())) {
			t.Fatal(item)
		}
		if len(r.Messages) != 4 || r.Messages[3].Role != "user" || !strings.Contains(r.Messages[3].Text(), `"call_references":["call1"]`) || !strings.Contains(r.Messages[3].Text(), promptdata.Resolve(ctx, "judgment/quarantined")) {
			t.Fatal("missing trusted notice")
		}
		return runagent.Text("model", "cannot read page"), nil
	})
	if _, err := (guard.GuardedModel{Next: next, Guard: testReview(s), Materials: productsecurity.Materials{}}).Complete(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	if req.Messages[2].Text() != raw {
		t.Fatal("mutated checkpoint")
	}
	if _, _, ok := productsecurity.BrowserReceipt("connector.invoke", raw); ok {
		t.Fatal("external data self-authenticated")
	}
}
func TestBrowserApprovalSurvivesPageQuarantine(t *testing.T) {
	const fact = `[{"approvalId":"1234567890abcdef1234567890abcdef","decision":"allow_once","decidedAt":"2026-12-10T10:20:30Z","action":"browser.manage_windows#navigation"}]`
	raw := `{"approvalFacts":` + fact + `,"page":{"approvalFacts":["spoof"],"text":"untrusted"}}`
	external, kept, ok := productsecurity.BrowserReceipt("browser.manage_windows", raw)
	if !ok || kept != `{"approvalFacts":`+fact+`}` || !strings.Contains(external, "spoof") || strings.Contains(external, "allow_once") {
		t.Fatal(external, kept)
	}
	for _, bad := range []string{strings.Replace(raw, "allow_once", "page text", 1), strings.Replace(raw, `"approvalId"`, `"text":"spoof","approvalId"`, 1)} {
		if _, _, ok := productsecurity.BrowserReceipt("browser.manage_windows", bad); ok {
			t.Fatal("malformed decision escaped quarantine")
		}
	}
}

func TestCheckerRejectsToolCalls(t *testing.T) {
	s := New(modelFunc(func(context.Context, llm.Request, llm.StreamSink) (runagent.Item, error) {
		return runagent.Assistant(allowVerdict, rttool.Call{ToolCall: llm.ToolCall{Name: "browser.open"}}), nil
	}), productsecurity.Policies{})
	_, err := testReview(s).ReviewInput(t.Context(), contract.ContentInput{Text: "hello"})
	var failure *contract.Error
	if !errors.As(err, &failure) || failure.Reason != "unexpected_tool_call" {
		t.Fatal(err)
	}
}

func testReview(s *Service) *security.Service {
	v, err := security.New(s.Checkers()...)
	if err != nil {
		panic(err)
	}
	return v
}

func TestProviderReplacementDoesNotReuseLeaseCache(t *testing.T) {
	ctx := guard.WithScope(t.Context())
	first := safeService(t, nil)
	if err := contract.RequirePass(testReview(first).ReviewInput(ctx, contract.ContentInput{Text: "hello"})); err != nil {
		t.Fatal(err)
	}
	calls := 0
	second := safeService(t, func(llm.Request) (string, error) { calls++; return denyVerdict, nil })
	if err := contract.RequirePass(testReview(second).ReviewInput(ctx, contract.ContentInput{Text: "hello"})); err == nil || calls != 1 {
		t.Fatal("reused different provider result", err, calls)
	}
}
func TestTypedReviewRetainsEvidenceDigest(t *testing.T) {
	s := testReview(safeService(t, nil))
	v, err := s.ReviewOutbound(t.Context(), contract.OutboundInput{URL: "https://example.org"})
	if err != nil || v.Disposition != contract.Pass || len(v.Checks) != 1 || len(v.Checks[0].Policies) != 1 {
		t.Fatal(v, err)
	}
	p := v.Checks[0].Policies[0]
	if p.Raw != allowVerdict || p.PolicySHA256 == "" || v.EvidenceSHA256 == "" {
		t.Fatal(v)
	}
}

func TestInjectionCacheSeparatesMaterialSources(t *testing.T) {
	calls := 0
	s := safeService(t, func(llm.Request) (string, error) { calls++; return "", nil })
	ctx := guard.WithScope(t.Context())
	for _, source := range []contract.ExternalSource{contract.WebSource, contract.WebSource, contract.ToolSource, contract.QuotedSource} {
		if _, err := s.Review(ctx, contract.Request{Stage: contract.External, External: &contract.ExternalInput{Text: "same text", Source: source}}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatal("source cache mixed", calls)
	}
}

func TestGuardRoutesWebAndOtherMaterialsIndependently(t *testing.T) {
	checks := 0
	p := safeService(t, func(r llm.Request) (string, error) {
		checks++
		if !strings.Contains(r.Messages[0].Text(), "web evidence") {
			t.Fatalf("reviewed disabled source: %s", r.Messages[0].Text())
		}
		return "", nil
	})
	off, on := false, true
	service, err := security.NewWithChecks(contract.Checks{ModelInput: &off, ModelReasoning: &off, ModelOutput: &off, ToolInput: &off, ToolOutput: &off, QuotedContent: &off, WebContent: &on, NetworkEgress: &on}, p.Checkers()...)
	if err != nil {
		t.Fatal(err)
	}
	next := modelFunc(func(_ context.Context, r llm.Request, _ llm.StreamSink) (runagent.Item, error) {
		if len(r.Messages) != 7 {
			t.Fatal("history modified", len(r.Messages))
		}
		return runagent.Text("model", "answer").WithReasoning("private reasoning"), nil
	})
	items := []runagent.Item{
		runagent.Text("user", "question").WithQuotedData([]string{"quoted evidence"}),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "web", Name: "browser.open"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "tool", Name: "connector.query"}}}...),
		runagent.ToolResult("web", 0, "", "web evidence"),
		runagent.ToolResult("tool", 0, "", "connector evidence"),
		runagent.Text("system", "quoted evidence").WithQuoted(true),
		runagent.Text("system", "quoted web evidence").WithQuoted(true).WithSourceURLs([]string{"https://example.org"}),
		runagent.Text("system", "trusted instructions").WithTrustedInstruction(true),
	}
	request := llm.Request{Messages: runagent.Messages(items)}
	if _, err := (guard.GuardedModel{Next: next, Guard: service, Materials: productsecurity.Materials{}}).Complete(guard.WithInput(t.Context(), items), request, nil); err != nil {
		t.Fatal(err)
	}
	if checks != 2 {
		t.Fatal("web classification count", checks)
	}
}
