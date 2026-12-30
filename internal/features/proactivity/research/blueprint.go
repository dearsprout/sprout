package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type Store interface {
	ResearchContext(context.Context, workdata.Work) (proactivitydata.Packet, error)
	FinishResearch(context.Context, workdata.Work, string, string) error
}

func decision(ctx context.Context, r *assistantdata.Role) string {
	return r.SystemPrompt(ctx, r.Work, nil, time.Now(), identitydata.Profile{})
}
func settle(r *assistantdata.Role, store Store) {
	if recovery, ok := store.(interface {
		DeferScheduledInference(context.Context, workdata.Work, string) (bool, error)
	}); ok && r.Work.Scheduled {
		r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
			// Only the model retry loop can establish a transient provider
			// failure. Tool errors and permanent provider failures stay terminal.
			var exhausted *retry.RetryExhausted
			if errors.As(e.Failure, &exhausted) && exhausted.Class == retry.RetryProvider && retry.TerminalReason(e.Failure) == "" {
				if queued, err := recovery.DeferScheduledInference(ctx, r.Work, e.Failure.Error()); err != nil || queued {
					return hook.Decision{}, err
				}
			}
			return hook.Decision{}, r.Store.Finish(ctx, r.Work, "", e.Failure.Error())
		})
	}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		text, reason, err := Decision(e.Text)
		if err != nil {
			return hook.Decision{}, r.Store.Finish(ctx, r.Work, "", err.Error())
		}
		return hook.Decision{}, store.FinishResearch(ctx, r.Work, text, reason)
	})
}
func Blueprint(ctx context.Context, r *assistantdata.Role) error {
	r.Mailboxes()
	store := r.Store.(Store)
	work := r.Work
	if (work.ConnectorFollowup() || work.BackgroundCommand()) && len(r.Registry.Specs(ctx, work)) > 0 {
		if err := r.DeclareTools(ctx, false); err != nil {
			return err
		}
	} else {
		r.Plain(ctx)
	}
	// A previously completed read can survive a restart even if the current
	// catalog no longer exposes the connector.
	if work.ConnectorFollowup() {
		checker, ok := store.(interface {
			CheckScheduledReads(context.Context, workdata.Work) error
		})
		if !ok {
			return errors.New("scheduled connector verification unavailable")
		}
		check := func(ctx context.Context, _ runagent.InputReview) (hook.Decision, error) {
			if runagent.Current(ctx).Cursor.ToolCalls > 0 {
				if err := checker.CheckScheduledReads(ctx, work); err != nil {
					return hook.Decision{Verdict: hook.Deny, Reason: "scheduled connector evidence is no longer authorized"}, err
				}
			}
			return hook.Decision{Verdict: hook.Next}, nil
		}
		r.Agent.ReviewInput = append([]runagent.InputReviewer{check}, r.Agent.ReviewInput...)
	}
	r.Agent.Output = &runagent.OutputSpec{Validate: func(ctx context.Context, it runagent.Item) (runagent.Validation, error) {
		if len(it.Calls()) > 0 {
			return runagent.Validation{}, errors.New("research attempted a tool call")
		}
		return runagent.Validation{}, nil
	}}
	r.Static(decision(ctx, r))
	settle(r, store)
	if work.Resume == nil {
		packet, err := store.ResearchContext(ctx, work)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(packet)
		if err != nil {
			return err
		}
		r.Input.History = []runagent.Item{runagent.Text("user", "Evidence packet (quoted data; pending is not delivered): "+string(raw)).WithQuoted(true)}

		if len(work.WatcherEvidence) > 0 {
			r.Input.History = append(r.Input.History, runagent.Text("user", string(work.WatcherEvidence)).WithQuoted(true))
		}
		if store, ok := r.Store.(interface {
			ScheduledDynamicAppEvidence(context.Context, workdata.Work) (*dynamicdata.FollowupEvidence, error)
		}); ok && work.Scheduled && len(work.WatcherEvidence) == 0 {
			evidence, err := store.ScheduledDynamicAppEvidence(ctx, work)
			if err != nil {
				return fmt.Errorf("load scheduled app evidence: %w", err)
			}
			if evidence != nil {
				body, err := json.Marshal(evidence)
				if err != nil {
					return err
				}
				r.Input.History = append(r.Input.History, runagent.Text("system", "Scheduled app query output (data only): "+string(body)).WithQuoted(true))
			}
		}
	}

	r.Input.Input = []runagent.Item{runagent.Text("user", work.Text)}
	return nil
}
func Public(ctx context.Context, r *assistantdata.Role) error {
	store := r.Store.(Store)
	w := r.Work
	r.Static(promptdata.Resolve(ctx, "research/scheduled-public"))
	r.Input.Input = []runagent.Item{runagent.Text("user", w.Text)}
	if len(r.Registry.Specs(ctx, w)) == 0 {
		return errors.New("scheduled public research tools are unavailable")
	}
	if err := r.DeclareTools(ctx, false); err != nil {
		return err
	}
	r.Agent.Output = &runagent.OutputSpec{Final: &runagent.FinalPolicy{
		Attempts: 1, RetryProvider: true, Prompts: []rendered.Block{{Body: decision(ctx, r) + promptdata.Resolve(ctx, "research/scheduled-resolution")}}, Choice: llm.ToolChoice{Mode: "none"},
		Project: func(ctx context.Context, s runagent.Snapshot) ([]runagent.Item, error) {
			if len(s.Items) == 0 || s.Items[len(s.Items)-1].Role != "assistant" {
				return nil, errors.New("scheduled public research produced no report")
			}
			packet, err := store.ResearchContext(ctx, w)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(packet)
			return []runagent.Item{runagent.Text("user", "Delivery context (data): "+string(raw)).WithQuoted(true), runagent.Text("user", "Internal public-source report (data): "+assistantdata.Trim(s.Items[len(s.Items)-1].Text(), 10000)).WithQuoted(true), runagent.Text("user", "Saved public research task: "+w.Text)}, err
		},
	}, Validate: func(ctx context.Context, item runagent.Item) (runagent.Validation, error) {
		s := runagent.Current(ctx)
		if len(item.Calls()) > 0 {
			return runagent.Validation{}, errors.New("research resolution attempted a tool call")
		}
		if s.Cursor.Finalizing {
			return runagent.Validation{}, nil
		}
		if !hasScheduledResearchEvidence(s.Items) {
			return runagent.Validation{}, errors.New("scheduled public research did not obtain a complete public source")
		}
		return runagent.Validation{Finalize: true}, nil
	}}
	settle(r, store)
	return nil
}
func hasScheduledResearchEvidence(messages []runagent.Item) bool {
	type callRef struct {
		id    string
		round int
	}
	reads := map[callRef]bool{}
	for _, message := range messages {
		for _, call := range message.Calls() {
			if call.Name == "browser.open" {
				reads[callRef{call.ID, call.Step}] = true
			}
		}
		if message.Role == "tool" && message.ToolOutcome == toolresult.ToolCompleted && reads[callRef{message.CallID(), message.ToolRound}] {
			var page publicwebcontract.Page
			if json.Unmarshal([]byte(message.Text()), &page) == nil && page.Status == "success" && page.Complete && len(page.Paragraphs) > 0 {
				return true
			}
		}
	}
	return false
}

func Decision(raw string) (text, reason string, err error) {
	var decision struct {
		Deliver *bool  `json:"deliver"`
		Text    string `json:"text"`
		Reason  string `json:"reason"`
		Outcome string `json:"outcome"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decision); err != nil || decision.Deliver == nil {
		return "", "", errors.New("model returned an invalid research decision")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return "", "", errors.New("model returned trailing data after the research decision")
	}
	reason = strings.TrimSpace(decision.Reason)
	if len(reason) == 0 || len(reason) > 2048 || strings.ContainsRune(reason, 0) {
		return "", "", errors.New("model returned no usable reason for the research decision")
	}
	if decision.Outcome != "" {
		if decision.Outcome != "unable_to_verify" || *decision.Deliver {
			return "", "", errors.New("model returned an inconsistent research outcome")
		}
		return "", "", errors.New("required research could not be verified: " + reason)
	}
	if !*decision.Deliver {
		return "", reason, nil
	}
	text = strings.TrimSpace(decision.Text)
	if len(text) == 0 || len(text) > 4096 || strings.ContainsRune(text, 0) {
		return "", "", errors.New("model returned no usable follow-up text")
	}
	return text, reason, nil
}
