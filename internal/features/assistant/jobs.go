package assistant

import (
	"context"
	"errors"
	"strings"

	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	agentrole "github.com/dearsprout/sprout/internal/features/roles"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runner "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	toolharness "github.com/dearsprout/sprout/internal/runtime/tool"
	harnesssecurity "github.com/dearsprout/sprout/internal/security/material"
	securitycontract "github.com/dearsprout/sprout/internal/security/review"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const maxRounds = 8

func (r *Runtime) execute(ctx context.Context, work workdata.Work) error {
	ctx = llm.WithCategory(ctx, work.Kind)
	ctx = telemetry.With(ctx, "work_id", work.ID, "session_id", work.SessionID, "work_class", work.Kind)
	if store, ok := r.store.(interface {
		TrackProgress(context.Context, workdata.Work) (*progress.Tracker, func())
	}); ok {
		tracker, release := store.TrackProgress(ctx, work)
		defer release()
		ctx = progress.With(ctx, tracker)
		ctx = progress.WithCall(ctx, work.ID)
	}
	ctx, err := r.workPromptContext(ctx, work)
	if err != nil {
		if work.Failures >= maxWorkFailures && errors.Is(err, recorderr.ErrInvalid) {
			return r.store.Finish(ctx, work, "", "saved work has no valid prompt snapshot")
		}
		return err
	}
	ctx = r.bindAgent(ctx, work)
	if r.definitions != nil {
		if _, ok := ctx.Value(boundAgent{}).(Definition); !ok && work.Kind != onboardingdata.OnboardingTourWorkKind {
			return r.store.Finish(ctx, work, "", "agent definition unavailable")
		}
	}
	return r.handlers.Execute(harnesssecurity.WithScope(securitycontract.WithIdentity(ctx, securitycontract.Scope{SessionID: work.SessionID, WorkID: work.ID})), work)
}

func (r *Runtime) definition(ctx context.Context, work workdata.Work) runner.Agent {
	if d, ok := ctx.Value(boundAgent{}).(Definition); ok {
		return d.Agent
	}
	ref := work.Model
	if ref == "" {
		ref = "default"
	}
	return runner.Agent{ID: "conversation", Model: runner.Model{Ref: ref}, Tools: []string{"*"}, Budget: runner.Budget{MaxSteps: maxRounds}}
}

func workModelRef(requested, bound string) string {
	// A provider may return an unqualified model ID such as "org/model".
	_, name, _ := strings.Cut(bound, "/")
	if requested == name || !strings.Contains(requested, "/") {
		return bound
	}
	return requested
}

func (r *Runtime) roleJob(build assistantdata.Blueprint) job.Handler[workdata.Work] {
	return func(ctx context.Context, w workdata.Work) error {
		a := r.definition(ctx, w)
		if a.Model.Runtime != "" {
			w.Model = a.Model.Ref
			w.BrowserImageModel = ""
			w.BoundImageInput = &a.Model.ImageInput
		}
		// The parent chooses its own model. Browser tools and the child
		// inference must both use the browser definition pinned at admission.
		if w.DelegationRole == workdata.DelegationBrowser && a.ID == "browser" {
			w.Model = a.Model.Ref
			if a.Model.ImageInput {
				w.BrowserImageModel = a.Model.Ref
			}
		}
		if a.Budget.MaxToolCalls == 0 {
			a.Budget.MaxToolCalls = 128
		}
		a.Budget.Retries = conversationRecoveryPolicy()
		a.Budget.Notices = map[harness.RetryClass]string{harness.RetryOutputLimit: modelRecoveryNotice(ctx, harness.RetryOutputLimit), harness.RetryThinkingOnly: modelRecoveryNotice(ctx, harness.RetryThinkingOnly)}
		env := assistantdata.Role{Work: w, Store: r.store, Log: r.log, Registry: r.tools, Skills: r.skills, Authorizer: r.authorizer, Lease: r.lease, Agent: a, Discussion: r.Editorial().Discussion}
		agentrole.Bind(&env, r.documents)
		env.ObserveText = func(ctx context.Context, task observation.Task) (string, error) {
			task.Proposals = nil
			result, err := runObservation(ctx, r.entry, a, task)
			return result.Message.Text(), err
		}
		env.ObserveImages = func(ctx context.Context, task observation.Task) (string, error) {
			visual := a
			if !visual.Model.ImageInput && r.definitions != nil {
				visual = r.captured(ctx)["browser"].Agent
			}
			if !visual.Model.ImageInput {
				return "", errors.New("no image_input model available")
			}
			task.Proposals = nil
			result, err := runObservation(ctx, r.entry, visual, task)
			return result.Message.Text(), err
		}
		env.Allowed = func(ctx context.Context, call toolharness.Call) bool { return r.allowedCall(ctx, w, call) }
		if d, ok := ctx.Value(boundAgent{}).(Definition); ok {
			env.SkillNames = d.Skills
		} else {
			env.SkillNames = []string{"*"}
		}
		env.Input = runner.RunInput{RunID: w.ID, Model: w.Model, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, Scope: runner.Scope{Principal: w.SessionID, Origin: w.Kind, ParentRunID: w.ParentID, Depth: w.DelegationDepth}}
		if m, ok := BoundModel(ctx); ok && m.Runtime == "" {
			env.Input.Model = workModelRef(env.Input.Model, m.Ref)
		}
		if err := build(ctx, &env); err != nil {
			return env.Failure(ctx, err)
		}
		if env.Settled {
			return nil
		}
		if w.Failures >= maxWorkFailures && (w.Resume == nil || !w.Resume.Cursor.Completed) {
			return env.Failure(ctx, errors.New("work could not be restored after three recorded failures"))
		}
		_, err := r.entry(ctx, &env.Agent, env.Input, env.Sink)
		if err == nil {
			return nil
		}
		var stream *runner.StreamError
		var persistence *runner.PersistenceError
		if errors.As(err, &stream) || errors.As(err, &persistence) || ctx.Err() != nil || errors.Is(err, job.ErrLease) {
			return err
		}
		return env.Failure(ctx, err)
	}
}
