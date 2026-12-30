package settings

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	adapter "github.com/dearsprout/sprout/internal/adapters/securitymodel"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	security "github.com/dearsprout/sprout/internal/security"
	"github.com/dearsprout/sprout/internal/security/policy"
	contract "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func SecurityServices(cfg Options, log *slog.Logger, prompts contract.Policies, human contract.EgressApproval, observe llm.Observer, client *llm.Client) (*security.Service, permissions.ApprovalReviewers, error) {
	models := map[string]contract.Model{}
	for name := range cfg.Security.ActiveServices() {
		spec, ok := cfg.Security.Services[name]
		if !ok {
			return nil, permissions.ApprovalReviewers{}, errors.New("security service missing")
		}
		var generator contract.Model
		var transport http.RoundTripper
		endpoint, err := url.Parse(spec.BaseURL)
		if err != nil {
			return nil, permissions.ApprovalReviewers{}, errors.New("invalid review endpoint")
		}
		// Plain HTTP is accepted only for loopback services, which bypass the proxy.
		if endpoint.Scheme == "https" && cfg.Route != nil {
			transport = cfg.Route.EndpointTransport(endpoint)
		}
		if spec.Protocol != "systemone" {
			suffix := "/chat/completions"
			if spec.Protocol == "responses" {
				suffix = "/responses"
			}
			generator = inference.NewWithTransport(inference.Config{Endpoint: strings.TrimRight(spec.BaseURL, "/") + suffix, Model: spec.Model, APIKey: spec.APIKey}, transport)
		}
		s := adapter.New(name, spec, log, generator)
		s.Transport = transport
		s.ProviderID, s.Observer = cfg.ReviewProviders[name], observe
		if spec.Protocol == "systemone" {
			s.DecodeUsage = inference.DecodeUsage
			models[name] = adapter.DecisionAdapter{Service: s}
		} else {
			models[name] = s
		}
	}
	checkers := []contract.Checker{}
	for _, stage := range []contract.Stage{contract.Input, contract.Generated, contract.ToolCalls, contract.External, contract.Outbound} {
		rc := cfg.Security.ForStage(stage)
		if !rc.Enabled {
			continue
		}
		ps := policy.NewConfigured(models[rc.Service], prompts, rc)
		checkers = append(checkers, security.ConfiguredChecker{Next: ps.Stage(stage), Config: rc, Human: human})
	}
	judge, err := security.NewWithChecks(cfg.Security.Checks(), checkers...)
	if err != nil {
		return nil, permissions.ApprovalReviewers{}, err
	}
	var reviewer permissions.ApprovalReviewers
	if a := cfg.Security.Approval; a.Model.Enabled {
		local := models[a.Model.Service]
		if a.Model.Service == "" {
			local = adapter.New("builtin", contract.ModelServiceConfig{Protocol: "builtin", Concurrency: 4, QueueCapacity: 16, Thinking: llm.ThinkingDisabled}, log, builtinApproval{client})
		}
		reviewer = policy.NewConfigured(local, prompts, a.Model.ReviewConfig).ApprovalReviewers(a)
		spec := cfg.Security.Services[a.Model.Service]
		if a.Model.Service == "" {
			// Parallel calls in one turn must wait instead of falling back to a card.
			spec.Concurrency, spec.QueueCapacity = 4, 16
		}
		remote := adapter.New("external", contract.ModelServiceConfig{Protocol: "external", Concurrency: max(1, spec.Concurrency), QueueCapacity: spec.QueueCapacity}, log, approvalGenerator{})
		budget := a.Model.ReviewConfig
		// The driver verifies the model pinned in the work cursor on open.
		// The local review provider's name cannot identify this model.
		budget.Model = ""
		budget.InferenceTimeout = permissions.ExternalReviewTimeout
		reviewer = routeApprovals(reviewer, policy.NewConfigured(remote, prompts, budget).ApprovalReviewers(a))
	}
	if v := cfg.Security.Approval.Voice; v.Enabled {
		reviewer.Voice = policy.NewConfigured(models[v.Service], prompts, v.ReviewConfig).UserReviewer(v)
	}
	judge.SetAuditLogger(log)
	return judge, reviewer, nil
}

// Use the same client and pinned route table as the active run. Its observer
// accounts for this independent, tool-free call exactly once.
type builtinApproval struct{ client *llm.Client }

func (b builtinApproval) Complete(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	cp := agent.Current(ctx).Cursor
	if b.client == nil || cp.Model == "" || (cp.Runtime != "" && cp.Runtime != "builtin") || len(q.Tools) != 0 {
		return llm.Response{}, errors.New("missing builtin approval route")
	}
	q.Model = cp.Model
	ctx = llm.WithCategory(ctx, "approval."+contract.CurrentReviewCall(ctx).Stage)
	reply, err := b.client.Complete(ctx, q, nil)
	if err == nil && reply.StopReason != "end_turn" {
		return llm.Response{}, errors.New("incomplete approval response")
	}
	return reply, err
}

func OpenSecurityAudit(cfg Options) (*slog.Logger, func(), error) {
	return adapter.Audit(cfg.Home, cfg.Security.Storage, cfg.Security.Audit)
}
