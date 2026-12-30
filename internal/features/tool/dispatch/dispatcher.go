package dispatch

import (
	"context"

	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/inventory"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

// Dispatcher applies work-scoped policy to the catalog assembled by bootstrap.
type Dispatcher struct {
	*assistantdata.Registration
	HasImages func(context.Context) bool
	HasVideos func(context.Context) bool
}

func New() *Dispatcher {
	return &Dispatcher{Registration: &assistantdata.Registration{Entries: rttool.New[assistantdata.Entry](), Available: Available}}
}

func (r *Dispatcher) LookupEntry(name string) (assistantdata.Entry, bool) {
	return r.Entries.Lookup(name)
}

func (r *Dispatcher) ResearchInventory(ctx context.Context) []proactivitydata.ResearchTool {
	if r == nil {
		return nil
	}
	return inventory.Describe(ctx, r.Entries, r.HasImages != nil && r.HasImages(ctx), r.HasVideos != nil && r.HasVideos(ctx))
}

func Available(e assistantdata.Entry, work workdata.Work) bool {
	if e.Allowed != nil && !e.Allowed(work) {
		return false
	}
	if e.Scope == tooldata.UserCommand {
		return work.CanExecuteCommand()
	}
	if e.Scope == tooldata.UserDevice {
		return work.UserDeviceWork()
	}
	if work.Kind == workdata.KindAppTask {
		return e.Scope == tooldata.AppResearch
	}
	browser := work.DelegationRole == workdata.DelegationBrowser
	if e.Scope == tooldata.Report {
		return work.Kind == workdata.KindSubagent && browser && !work.DelegationContinuation && !work.Scheduled
	}
	if work.OnboardingPhase != "" || work.Kind == onboardingdata.OnboardingTourWorkKind {
		return false
	}
	research := e.Scope == tooldata.Research || e.Scope == tooldata.AppResearch
	if work.Kind == workdata.KindMailbox {
		return work.BoundConnectorReads() && (research || e.BoundReadTool())
	}
	if work.ScheduledPublicResearch {
		return research
	}
	if work.Kind == workdata.KindResearch {
		return work.ConnectorFollowup() && e.BoundReadTool()
	}
	if work.Kind == workdata.KindSubagent {
		switch work.DelegationRole {
		case workdata.DelegationAppBuilder:
			return false
		case workdata.DelegationBrowser:
			return e.Scope == tooldata.BrowserWindow || e.Scope == tooldata.BrowserPage
		case workdata.DelegationPublicResearch:
			return research
		}
		switch e.Scope {
		case tooldata.Coordinator:
			return work.CanCoordinate()
		default:
			return e.Scope == tooldata.Shared || research
		}
	}
	if e.Scope == tooldata.BrowserPage && !browser || e.Scope == tooldata.Installed && work.InstallationID == "" {
		return false
	}
	return !e.ForegroundOnly() || work.KindPolicy().Chat && !work.Scheduled
}

func (r *Dispatcher) Specs(ctx context.Context, work workdata.Work) []llm.Tool {
	specs := make([]llm.Tool, 0, r.Entries.Len())
	hasImages := r.HasImages != nil && r.HasImages(ctx)
	for _, name := range r.Entries.Names() {
		e := r.Entries.Get(name)
		if Available(e, work) && (e.Discoverable == nil || e.Discoverable(ctx)) && (hasImages || e.Provider != tooldata.Image) &&
			(e.Provider != tooldata.Video || r.HasVideos != nil && r.HasVideos(ctx)) {
			spec := e.Spec
			spec.Description = e.Description(ctx)
			specs = append(specs, spec)
		}
	}
	return specs
}

func (r *Dispatcher) HasEffect(call rttool.Call) bool {
	e, ok := r.LookupEntry(call.Name)
	if !ok {
		return false
	}
	if e.Resolve != nil {
		resolved, _, err := resolveCallEntry(e, call)
		return err == nil && resolved.Mode == tooldata.Change
	}
	return e.Mode == tooldata.Change
}

func resolveCallEntry(e assistantdata.Entry, call rttool.Call) (assistantdata.Entry, rttool.Arguments, error) {
	var args rttool.Arguments
	var err error
	if e.Validate != nil {
		args, err = e.Validate(e.Fields, call)
	} else if e.ArgumentLimit > 0 {
		args, err = rttool.DecodeArguments(call.Arguments, e.ArgumentLimit)
		if err == nil {
			args, err = rttool.ValidateArguments(e.Fields, args)
		}
	} else {
		args, err = rttool.ParseArguments(e.Fields, call.Arguments)
	}
	if err != nil || e.Resolve == nil {
		return e, args, err
	}
	return e.Resolve(args)
}

func (r *Dispatcher) IndependentRead(work workdata.Work, call rttool.Call) bool {
	e, ok := r.LookupEntry(call.Name)
	if !ok || !Available(e, work) || e.Mode == tooldata.Change || e.Approval != nil || e.Bind != nil || e.Resolve != nil {
		return false
	}
	return e.Mode == tooldata.Parallel
}
