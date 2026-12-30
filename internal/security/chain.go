// Package security supplies per-agent checks. No decision is cached across dispatches.
package security

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	review "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Check func(context.Context, tool.Action) (bool, error)

func onMatch(test Check, verdict hook.Verdict) tool.Authorizer {
	return func(ctx context.Context, a tool.Action) (hook.Decision, error) {
		if test == nil {
			return hook.Decision{}, errors.New("missing authorization check")
		}
		ok, err := test(ctx, a)
		if err != nil {
			return hook.Decision{}, err
		}
		if ok {
			return hook.Decision{Verdict: verdict}, nil
		}
		return hook.Decision{Verdict: hook.Next}, nil
	}
}
func Revocation(revoked Check) tool.Authorizer { return onMatch(revoked, hook.Deny) }
func Grants(granted Check) tool.Authorizer     { return onMatch(granted, hook.Allow) }

func ModelReview(classify func(context.Context, tool.Action) (permissions.Result, error)) tool.Authorizer {
	return func(ctx context.Context, a tool.Action) (hook.Decision, error) {
		if classify == nil {
			return hook.Decision{}, errors.New("missing model reviewer")
		}
		v, err := classify(ctx, a)
		if err != nil {
			return hook.Decision{}, err
		}
		switch v {
		case permissions.Allow:
			return hook.Decision{Verdict: hook.Allow}, nil
		case permissions.Deny:
			return hook.Decision{Verdict: hook.Deny}, nil
		case permissions.AskUser:
			return hook.Decision{Verdict: hook.Next}, nil
		}
		return hook.Decision{}, errors.New("invalid review")
	}
}
func HumanApproval(request func(context.Context, tool.Action) (string, error)) tool.Authorizer {
	return func(ctx context.Context, a tool.Action) (hook.Decision, error) {
		if request == nil {
			return hook.Decision{}, errors.New("missing approval service")
		}
		ref, err := request(ctx, a)
		return hook.Decision{Verdict: hook.Wait, Ref: ref}, err
	}
}
func latestQuestion(items []agent.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.Role == "user" && (it.Source == "user" || it.Source == "") && !it.Quoted && !it.TrustedInstruction {
			return it.Text()
		}
	}
	return ""
}

func PromptInjection(r review.InjectionReviewer) agent.InputReviewer {
	return func(ctx context.Context, in agent.InputReview) (hook.Decision, error) {
		if r == nil {
			return hook.Decision{}, errors.New("missing injection reviewer")
		}
		question := latestQuestion(in.Items)
		tools := make(map[string]string)
		for _, item := range in.Items {
			if item.Role == "assistant" {
				for _, call := range item.Calls() {
					tools[call.ID] = call.Name
				}
			}
			if !item.Quoted && item.Source != "tool" {
				continue
			}
			for _, p := range item.Message.Parts {
				text := p.Text
				if p.ToolResult != nil {
					for _, part := range p.ToolResult.Content {
						text += part.Text
					}
				}
				if text == "" {
					continue
				}
				if err := review.RequirePass(r.ReviewExternal(ctx, review.ExternalInput{ID: item.ID, User: question, Tool: tools[item.CallID()], Text: text})); err != nil {
					return hook.Decision{Verdict: hook.Deny}, err
				}
			}
		}
		return hook.Decision{Verdict: hook.Next}, nil
	}
}
func ContentSafety(r review.ContentReviewer) agent.OutputReviewer {
	return func(ctx context.Context, out agent.OutputReview) (hook.Decision, error) {
		if r == nil {
			return hook.Decision{}, errors.New("missing content reviewer")
		}
		question := latestQuestion(agent.Current(ctx).Items)
		var calls []tool.Call
		var text, reasoning string
		for _, p := range out.Message.Parts {
			if c := p.ToolCall; c != nil {
				calls = append(calls, tool.Call{ToolCall: llm.ToolCall{Arguments: c.Arguments, ID: c.ID, Name: c.Name}})
			}
			if p.Type == "reasoning" {
				reasoning += p.Text
			} else {
				text += p.Text
			}
		}
		for _, input := range []review.GeneratedInput{{Question: question, Text: text}, {Question: question, Text: reasoning, Reasoning: true}} {
			if input.Text != "" {
				if err := review.RequirePass(r.ReviewGenerated(ctx, input)); err != nil {
					return hook.Decision{Verdict: hook.Deny}, err
				}
			}
		}
		if len(calls) > 0 {
			if err := review.RequirePass(r.ReviewToolCalls(ctx, review.ToolInput{Question: question, Calls: calls})); err != nil {
				return hook.Decision{Verdict: hook.Deny}, err
			}
		}
		return hook.Decision{Verdict: hook.Next}, nil
	}
}
