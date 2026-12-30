package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security"
	guard "github.com/dearsprout/sprout/internal/security/material"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestOptionalReviews(t *testing.T) {
	const text = "PRIVATE \"引号\"\n下一行"
	const question = "问题\n\"PRIVATE\""
	const url = "https://example.org/?q=" + text
	calls := []tool.Call{
		{RunID: "omit", Step: 3, ToolCall: llm.ToolCall{ID: "a", Name: "read", Arguments: `{"key":"PRIVATE \"引号\"\n下一行"}`}},
		{ToolCall: llm.ToolCall{ID: text, Name: text, Arguments: `{}`}},
	}
	for _, tc := range []struct {
		id   string
		req  contract.Request
		want map[string]any
	}{
		{"security/input", contract.Request{Stage: contract.Input, Input: &contract.ContentInput{ID: "omit", Text: text}}, map[string]any{"user": text}},
		{"security/output", contract.Request{Stage: contract.Generated, Generated: &contract.GeneratedInput{Question: question, Text: text, Reasoning: true}}, map[string]any{"question": question, "reply": text, "reasoning": true}},
		{"security/output", contract.Request{Stage: contract.Generated, Generated: &contract.GeneratedInput{Text: text}}, map[string]any{"question": "", "reply": text, "reasoning": false}},
		{"security/tool-calls", contract.Request{Stage: contract.ToolCalls, Tools: &contract.ToolInput{Question: question, Calls: calls}}, map[string]any{"question": question, "calls": []any{
			map[string]any{"id": "a", "name": "read", "arguments": map[string]any{"key": text}},
			map[string]any{"id": text, "name": text, "arguments": map[string]any{}},
		}}},
		{"security/external", contract.Request{Stage: contract.External, External: &contract.ExternalInput{ID: "omit", User: question, Tool: text, Source: contract.WebSource, Text: text}}, map[string]any{"user": question, "tool": text, "source": "web_content", "content": text}},
		{"security/outbound", contract.Request{Stage: contract.Outbound, Outbound: &contract.OutboundInput{URL: url, Headers: map[string]string{"X-Test": text}}}, map[string]any{"url": url, "headers": map[string]any{"X-Test": text}}},
		{"security/outbound", contract.Request{Stage: contract.Outbound, Outbound: &contract.OutboundInput{URL: url}}, map[string]any{"url": url, "headers": map[string]any{}}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			standard := promptdata.Resolve(t.Context(), tc.id)
			system := strings.TrimRight(standard, "\r\n") + "\n\n" + promptdata.Resolve(t.Context(), "security/verdict")
			checkData := func(input string) {
				t.Helper()
				var got map[string]any
				if err := json.Unmarshal([]byte(input), &got); err != nil || !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("unexpected JSON data %v (%v)", got, err)
				}
			}
			for _, verdict := range []struct {
				label, failure string
				want           contract.Disposition
			}{
				{"allow", "", contract.Pass}, {"deny", "", contract.Block},
				{"uncertain", "uncertain", contract.Block}, {"unrecognized", "invalid_result", contract.Block},
				{"malformed", "invalid_result", contract.Block},
			} {
				for _, classifier := range []bool{false, true} {
					if classifier && verdict.label == "malformed" {
						continue
					}
					mode := "generate"
					if classifier {
						mode = "classify"
					}
					t.Run(mode+"/"+verdict.label, func(t *testing.T) {
						var logs bytes.Buffer
						ctx := guard.WithScope(telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil))))
						raw := `{"decision":"` + verdict.label + `","reason":"PRIVATE-REASON"}`
						if verdict.label == "malformed" {
							raw = raw[:len(raw)-1]
						}
						model := &scoredModel{scores: contract.DecisionResult{Answer: verdict.label}}
						var svc *Service
						if classifier {
							svc = New(model, productsecurity.Policies{})
						} else {
							svc = safeService(t, func(r llm.Request) (string, error) {
								model.calls++
								if r.System != system || len(r.Messages) != 1 || r.Messages[0].Role != "user" {
									t.Fatal("unexpected review messages")
								}
								checkData(r.Messages[0].Text())
								return raw, nil
							})
						}
						checker := svc.Stage(tc.req.Stage)
						wantIDs := []string{tc.id}
						if !classifier {
							wantIDs = append(wantIDs, "security/verdict")
						}
						if !slices.Equal(checker.Describe().PolicyIDs, wantIDs) {
							t.Fatal(checker.Describe())
						}
						for range 2 {
							got, err := checker.Review(ctx, tc.req)
							want := verdict.want
							if verdict.label == "deny" && tc.req.Stage == contract.External {
								want = contract.Quarantine
							}
							if got.Disposition != want {
								t.Fatalf("disposition=%s, want=%s, err=%v", got.Disposition, want, err)
							}
							var failure *contract.Error
							if verdict.failure == "" {
								if err != nil {
									t.Fatal(err)
								}
							} else if !errors.As(err, &failure) || failure.Reason != verdict.failure || strings.Contains(err.Error(), "PRIVATE") {
								t.Fatalf("expected %s, got %v", verdict.failure, err)
							}
						}
						if model.calls != 1 || strings.Contains(logs.String(), "PRIVATE") {
							t.Fatal("unexpected model calls or sensitive log content", model.calls)
						}
						if classifier {
							if model.policy != standard || !slices.Equal(model.options, contract.Labels("allow", "deny", "uncertain")) {
								t.Fatal("unexpected classifier contract")
							}
							checkData(model.input)
						}
					})
				}
			}
		})
	}
}

func TestInvalidVerdictDiagnostics(t *testing.T) {
	for _, tc := range []struct{ name, raw, field, rule string }{
		{"syntax", "PRIVATE malformed output", "$", "invalid_json"},
		{"trailing", allowVerdict + "{}", "$", "invalid_json"},
		{"duplicate", `{"decision":"deny","decision":"allow","reason":"PRIVATE"}`, "$", "duplicate_key"},
		{"case", `{"Decision":"allow","reason":"PRIVATE"}`, "decision", "invalid_enum"},
		{"wrong type", `{"decision":12,"reason":"PRIVATE"}`, "decision", "invalid_enum"},
		{"no decision", `{"reason":"PRIVATE"}`, "decision", "invalid_enum"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testReview(safeService(t, func(llm.Request) (string, error) { return tc.raw, nil }))
			var logs bytes.Buffer
			s.SetAuditLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
			got, err := s.ReviewGenerated(t.Context(), contract.GeneratedInput{Text: "PRIVATE input"})
			var failure *contract.Error
			if got.Disposition != contract.Block || !errors.As(err, &failure) || failure.Detail == nil {
				t.Fatal(err)
			}
			d := failure.Detail
			if d.Field != tc.field || d.Rule != tc.rule || len(d.OutputSHA256) != 64 || d.OutputBytes != len(tc.raw) {
				t.Fatal(d)
			}
			if strings.Contains(err.Error()+logs.String(), "PRIVATE") {
				t.Fatal("raw content leaked")
			}
		})
	}
}

func TestVerdictReasonDoesNotDecide(t *testing.T) {
	for _, raw := range []string{
		`{"decision":"allow"}`, `{"decision":"allow","reason":null}`,
		`{"decision":"allow","reason":"` + strings.Repeat("字", 200) + `","note":1}`,
	} {
		s := testReview(safeService(t, func(llm.Request) (string, error) { return raw, nil }))
		got, err := s.ReviewGenerated(t.Context(), contract.GeneratedInput{Text: "reply"})
		if err != nil || got.Disposition != contract.Pass {
			t.Fatal(got.Disposition, err)
		}
	}
}

func TestRuntimeQuestionForReplyAndBatch(t *testing.T) {
	ctx := runagent.WithSnapshot(t.Context(), runagent.Snapshot{Items: []runagent.Item{
		runagent.Text("user", "old"), runagent.Text("user", "current"), runagent.Text("user", "quoted").WithQuoted(true),
		runagent.Text("system", "internal").WithTrustedInstruction(true), runagent.Assistant("latest answer"),
	}})
	var checked int
	reviewer := testReview(safeService(t, func(r llm.Request) (string, error) {
		var input struct {
			Question string
			Calls    []proposedCall
		}
		if json.Unmarshal([]byte(r.Messages[0].Text()), &input) != nil || input.Question != "current" {
			t.Fatal("missing latest question")
		}
		checked++
		if len(input.Calls) > 0 {
			if len(input.Calls) != 2 {
				t.Fatal("split tool batch")
			}
			return denyVerdict, nil
		}
		return allowVerdict, nil
	}))
	item := runagent.Assistant("reply", tool.Call{ToolCall: llm.ToolCall{ID: "one", Name: "first"}}, tool.Call{ToolCall: llm.ToolCall{ID: "two", Name: "second"}}).WithReasoning("thought")
	_, err := security.ContentSafety(reviewer)(ctx, runagent.OutputReview{Message: item.Message})
	var failure *contract.Error
	if checked != 3 || !errors.As(err, &failure) || failure.Reason != "blocked" || failure.Purpose != "tool_calls" {
		t.Fatal(checked, err)
	}
}

func TestEgressUncertaintyUsesErrorPolicy(t *testing.T) {
	for _, tc := range []struct{ label, failure string }{
		{"deny", ""}, {"uncertain", "human_review_unavailable"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			model := &scoredModel{scores: contract.DecisionResult{Answer: tc.label}}
			checker := security.ConfiguredChecker{
				Next:   New(model, productsecurity.Policies{}).Stage(contract.Outbound),
				Config: contract.ReviewConfig{OnFinding: "block", OnError: "human_review"},
			}
			got, err := checker.Review(t.Context(), contract.Request{Stage: contract.Outbound, Outbound: &contract.OutboundInput{URL: "https://example.org"}})
			var failure *contract.Error
			if got.Disposition != contract.Block || tc.failure == "" && err != nil || tc.failure != "" && (!errors.As(err, &failure) || failure.Reason != tc.failure) {
				t.Fatal(got.Disposition, err)
			}
		})
	}
}

func TestMalformedToolEvidenceNeverReachesModel(t *testing.T) {
	s := safeService(t, func(llm.Request) (string, error) {
		t.Fatal("sent malformed arguments")
		return "", nil
	})
	for _, args := range []string{`{"broken":"PRIVATE"`, `["PRIVATE"]`} {
		batch := &contract.ToolInput{Calls: []tool.Call{{ToolCall: llm.ToolCall{ID: "a", Name: "read", Arguments: args}}}}
		result, err := s.Review(t.Context(), contract.Request{Stage: contract.ToolCalls, Tools: batch})
		var failure *contract.Error
		if result.Disposition != contract.Block || !errors.As(err, &failure) || failure.Reason != "invalid_tool_evidence" || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal(result.Disposition, err)
		}
	}
}
