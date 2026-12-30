package material

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type inputKey struct{}

func WithInput(ctx context.Context, items []runagent.Item) context.Context {
	return context.WithValue(ctx, inputKey{}, items)
}

type Model interface {
	Complete(context.Context, llm.Request, llm.StreamSink) (llm.Response, error)
}
type GuardedModel struct {
	Next      Model
	Guard     contract.Reviewers
	Materials MaterialPolicy
}

// Complete gates text before inference and before any public stream is released.
// Reasoning is assessed as an internal contribution and never forwarded as a delta.
func (m GuardedModel) Complete(ctx context.Context, request llm.Request, sink llm.StreamSink) (reply llm.Response, failure error) {
	a := progress.Inference(ctx)
	if a.Role == "" {
		a.Role = llm.Category(ctx)
	}
	ctx = telemetry.With(ctx, "inference_id", a.ID, "role", a.Role, "model", redact.Log(request.Model), "step", a.Step, "attempt", a.Try)
	scope := progress.Review(ctx)
	if scope == nil {
		scope = progress.Begin(ctx, progress.Step{Kind: progress.InputReview, Role: a.Role})
		defer scope.End()
	}
	scope.Attempt(a.Try)
	started := time.Now()
	stage := "input_safety"
	defer func() {
		telemetry.Logger(ctx).InfoContext(ctx, "guarded inference finished", "duration_ms", time.Since(started).Milliseconds(), "stage", stage, "error_kind", failureCode(failure))
	}()
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	if m.Guard == nil || m.Next == nil {
		return llm.Response{}, &contract.Error{Purpose: "safety", Reason: "unavailable"}
	}
	if m.Materials == nil {
		return llm.Response{}, &contract.Error{Purpose: "materials", Reason: "unavailable"}
	}
	var policyErr error
	ctx, policyErr = m.Materials.Capture(ctx)
	if policyErr != nil {
		return llm.Response{}, &contract.Error{Purpose: "policy", Reason: "invalid_policy"}
	}
	if contract.CacheFrom(ctx) == nil {
		ctx = WithScope(ctx)
	}
	source, _ := ctx.Value(inputKey{}).([]runagent.Item)
	if source == nil {
		source = runagent.Current(ctx).Items
	}
	items := make([]runagent.Item, len(request.Messages))
	for i, msg := range request.Messages {
		if len(source) == len(items) {
			items[i] = source[i]
			items[i].Images = nil
		}
		items[i].Message = msg
	}
	items, question, err := m.reviewItems(ctx, items, nil, &stage)
	if err != nil {
		return llm.Response{}, err
	}
	request.Messages = runagent.Messages(items)
	var events []llm.StreamEvent
	var streamed strings.Builder
	size := 0
	var buffered llm.StreamSink
	if sink != nil {
		buffered = func(e llm.StreamEvent) error {
			size += len(e.Text) + len(e.ItemID) + 64
			if size > 2<<20 || len(events) >= 16384 {
				return &contract.Error{Purpose: "safety", Reason: "output_budget_exceeded"}
			}
			if e.Kind == llm.TextDelta {
				streamed.WriteString(e.Text)
			}
			events = append(events, e)
			return ctx.Err()
		}
	}
	stage = "provider"
	providerStart := time.Now()
	log := telemetry.Logger(ctx)
	reply, err = llm.CompleteObserved(ctx, m.Next, request, buffered, func(resolved context.Context) (context.Context, func()) {
		log = telemetry.Logger(resolved)
		providerStart = time.Now()
		return observeProvider(resolved, request, scope)
	})
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) {
		log = log.With("http_status", httpErr.StatusCode, "response_summary", httpErr.ResponseSummary)
	}
	call := llm.Call{Category: llm.Category(ctx), Usage: reply.Usage.Reported(err), Failed: err != nil}
	last := scope.ProviderDone(call.Usage.InputTokens+call.Usage.OutputTokens, err == nil)
	log.With(call.LogFields()...).InfoContext(ctx, "provider inference finished", "duration_ms", time.Since(providerStart).Milliseconds(),
		"thinking_chars", max(last.Thinking, utf8.RuneCountInString(reply.Message.Reasoning())),
		"output_chars", max(last.Output, utf8.RuneCountInString(reply.Message.Text())), "error_kind", failureCode(err))
	if err != nil {
		return llm.Response{}, err
	}
	stage = "output_safety"
	outputs := []string{reply.Message.Text(), streamed.String()}
	if reply.Message.Reasoning() != "" {
		if err := reviewGenerated(ctx, m.Guard, question, []string{reply.Message.Reasoning()}, true); err != nil {
			return llm.Response{}, err
		}
	}
	if len((runagent.Item{Message: reply.Message}).Calls()) > 0 {
		if err := contract.RequirePass(m.Guard.ReviewToolCalls(ctx, contract.ToolInput{Question: question, Calls: (runagent.Item{Message: reply.Message}).Calls()})); err != nil {
			return llm.Response{}, err
		}
	}
	if err := reviewGenerated(ctx, m.Guard, question, outputs, false); err != nil {
		return llm.Response{}, err
	}
	stage = "stream_delivery"
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		if err := sink.Send(event); err != nil {
			return llm.Response{}, err
		}
	}
	stage = "complete"
	return reply, nil
}

// Log bounded error categories only, never provider bodies or classified text.
func failureCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var judgment *contract.Error
	if errors.As(err, &judgment) {
		return judgment.Purpose + ":" + judgment.Reason
	}
	var protocol *llm.ProtocolError
	if errors.As(err, &protocol) {
		return string(protocol.Kind)
	}
	var http *llm.HTTPError
	if errors.As(err, &http) {
		return "provider_http_error"
	}
	return "failed"
}

// Prepare applies the same material policy to incremental inputs. Prior
// items identify tools but are not sent or classified again.
func (m GuardedModel) Prepare(ctx context.Context, items []runagent.Item) ([]runagent.Item, error) {
	if m.Guard == nil || m.Materials == nil {
		return nil, &contract.Error{Purpose: "safety", Reason: "unavailable"}
	}
	ctx, err := m.Materials.Capture(ctx)
	if err != nil {
		return nil, &contract.Error{Purpose: "policy", Reason: "invalid_policy"}
	}
	stage := "input_safety"
	filtered, _, err := m.reviewItems(ctx, items, runagent.Current(ctx).Items, &stage)
	return filtered, err
}

func (m GuardedModel) reviewItems(ctx context.Context, items, prior []runagent.Item, stage *string) ([]runagent.Item, string, error) {
	var inputs []string
	question := ""
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role == "user" && !items[i].Quoted && !items[i].TrustedInstruction {
			question = items[i].Text()
			inputs = append(inputs, question)
			break
		}
	}
	if err := reviewInputs(ctx, m.Guard, inputs); err != nil {
		return nil, "", err
	}
	if len(inputs) == 0 {
		for i := len(prior) - 1; i >= 0; i-- {
			it := prior[i]
			if it.Role == "user" && !it.Quoted && !it.TrustedInstruction {
				question = it.Text()
				break
			}
		}
	}
	*stage = "input_injection"

	// Host schemas and already-authorized skill instructions retain their trust.
	// Tool data and quoted summaries retain their untrusted provenance.
	var fragments []string
	var positions []int
	var embedded []contract.ExternalInput
	receipts := map[int]string{}
	callNames := map[string]string{}
	for _, it := range prior {
		for _, c := range it.Calls() {
			callNames[c.ID] = c.Name
		}
	}
	for i, item := range items {
		if item.Role == "assistant" {
			for _, call := range item.Calls() {
				callNames[call.ID] = call.Name
			}
		}
		for _, text := range item.QuotedData {
			embedded = append(embedded, contract.ExternalInput{User: question, Tool: callNames[item.CallID()], Text: text, Source: m.Materials.Source(callNames[item.CallID()], item.SourceURLs, true)})
		}
		if (item.Role == "tool" || item.Quoted) && !item.TrustedInstruction {
			positions = append(positions, i)
			text := item.Text()
			if item.Role == "tool" {
				if external, receipt, ok := m.Materials.Split(callNames[item.CallID()], text); ok {
					text = external
					receipts[i] = receipt
				}
			}
			fragments = append(fragments, text)
		}
	}
	if err := reviewEmbedded(ctx, m.Guard, embedded); err != nil {
		return nil, "", err
	}
	verdicts := make([]bool, len(fragments))
	var err error
	for n, text := range fragments {
		item := items[positions[n]]
		v, e := m.Guard.ReviewExternal(ctx, contract.ExternalInput{ID: item.CallID(), User: question, Tool: callNames[item.CallID()], Text: text, Source: m.Materials.Source(callNames[item.CallID()], item.SourceURLs, item.Role != "tool")})
		if e != nil {
			err = e
			break
		}
		verdicts[n] = v.Disposition == contract.Pass

	}
	if err != nil {
		return nil, "", err
	}
	for n, pass := range verdicts {
		if pass {
			continue
		}
		i := positions[n]
		item := items[i]
		item.SetText(m.Materials.Quarantined(ctx))
		if receipt, ok := receipts[i]; ok {
			item.SetText(receipt)
		}
		item.Images = nil

		item.SourceURLs = nil

		item.QuotedData = nil

		items[i] = item
		notice := m.Materials.Notice(ctx, item.CallID())
		items = append(items, runagent.Text("system", notice).WithTrustedInstruction(true))
	}
	return items, question, nil
}
