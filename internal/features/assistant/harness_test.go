package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	catalog "github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	agentrole "github.com/dearsprout/sprout/internal/features/roles"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type traceLog struct {
	agent.MemoryLog
	mu    sync.Mutex
	roles map[string]*assistantdata.Role
	last  runFixture
	stop  string
}

func fixtureRuntime(store Store, m llm.Provider, skills *skills.Catalog, docs *identity.Documents, tools *toolspkg.Registry, auth Authorizer) *Runtime {
	l := &traceLog{roles: map[string]*assistantdata.Role{}}
	if m == nil {
		m = inference.New(inference.Config{})
	}
	engine := runtimetest.New(m, l)
	declarations := catalog.Blueprints()
	for name, build := range declarations {
		declarations[name] = func(ctx context.Context, r *assistantdata.Role) error {
			if err := build(ctx, r); err != nil {
				return err
			}
			return l.seed(ctx, r)
		}
	}
	key := func(w workdata.Work) string {
		if w.Kind == "" {
			return "chat"
		}
		return catalog.Key(w)
	}
	return New(catalog.Entry(engine), l, declarations, key, store, skills, docs, tools, auth)
}
func (l *traceLog) seed(ctx context.Context, r *assistantdata.Role) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Input.RunID == "" {
		r.Input.RunID = "fixture"
	}
	id := r.Input.RunID
	l.roles[id] = r
	if v := r.Work.Resume; v != nil {
		if _, _, found, _ := l.MemoryLog.Load(ctx, id); found {
			return nil
		}
		cp := v.Cursor
		if cp.Model == "" {
			cp.Model = r.Agent.Model.Ref
		}
		if r.Agent.Registry != nil {
			cp.Versions = rttool.NewExecutor(r.Agent.Registry, nil).Versions()
		}
		if cp.Version == 0 {
			return errors.New("invalid run cursor")
		}
		return l.MemoryLog.Commit(ctx, job.Lease{}, id, v.Items, cp)
	}
	return nil
}
func system(r *assistantdata.Role) string {
	var s []string
	for _, b := range r.Agent.Prompts {
		s = append(s, b.Body)
	}
	return strings.Join(s, "\n")
}

var errTraceBoundary = errors.New("trace stopped at requested commit")

func (l *traceLog) Commit(ctx context.Context, lease job.Lease, id string, b []agent.Item, cp agent.Checkpoint) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop == "inbox" && len(b) > 0 && b[0].Event != nil && b[0].Event.Kind == "step_started" {
		return errTraceBoundary
	}
	if err := l.MemoryLog.Commit(ctx, lease, id, b, cp); err != nil {
		return err
	}
	r := l.roles[id]
	if r == nil {
		return nil
	}
	_, items, _, _ := l.MemoryLog.Load(ctx, id)
	f := project(cp, agent.View(items))
	f.System = system(r)
	for _, b := range agent.WithGuidance(nil, f.Messages) {
		f.System += "\n" + b.Body
		if b.ID == "process/recovery" {
			f.ProcessRecoveryInstructions = true
		}
	}
	f.Repairs = cp.Corrections
	f.SkillUses = skillcontext.SkillUses(f.Messages)
	f.QuickReplies = chatdata.OfferedReplies(f.Messages)
	f.SummaryDone = cp.Completed && cp.Finalizing
	f.Rejection = cp.Rejection
	f.Extension = max(0, cp.StepFloor-8-cp.DiscoverySteps)
	for _, it := range f.Messages {
		if it.TrustedInstruction {
			for _, n := range discovery.LoadedToolNamespaces(it.Text()) {
				if !slices.Contains(f.LoadedNamespaces, n) {
					f.LoadedNamespaces = append(f.LoadedNamespaces, n)
				}
			}
		}
	}
	if r.Work.DelegationContinuation {
		if cp.Finalizing && !cp.Completed {
			f.DelegationDecision = "pending"
		}
		if cp.Completed {
			var p struct {
				Action roles.Decision
				Text   string
			}
			if json.Unmarshal(f.Messages[len(f.Messages)-1].Structured, &p) == nil {
				f.Final = p.Text
				f.DelegationDecision = p.Action
			}
		}
	}
	if s, ok := r.Store.(interface {
		recordTrace(context.Context, workdata.Work, runFixture) error
	}); ok {
		if err := s.recordTrace(ctx, r.Work, f); err != nil {
			return err
		}
	}
	l.last = f
	if l.stop == "inbox" || l.stop == "tool" && len(b) > 0 && b[len(b)-1].Role == "tool" || l.stop == "model" && len(cp.Pending) > 0 {
		return errTraceBoundary
	}
	return nil
}
func (s *workStore) SaveDesk(ctx context.Context, w workdata.Work, d feeddata.Desk) error {
	return s.recordTrace(ctx, w, runFixture{Version: 1, Messages: []agent.Item{agent.Text("user", string(d.Plan))}, Feed: d.Generation, Final: d.Publication})
}
func (r *Runtime) declare(ctx context.Context, w workdata.Work) (*assistantdata.Role, error) {
	a := r.definition(ctx, w)
	a.Budget.MaxToolCalls = 128
	e := &assistantdata.Role{Work: w, Store: r.store, Log: r.log, Registry: r.tools, Skills: r.skills, SkillNames: []string{"*"}, Lease: r.lease, Agent: a, Discussion: r.Editorial().Discussion, Allowed: func(ctx context.Context, c rttool.Call) bool { return r.allowedCall(ctx, w, c) }}
	agentrole.Bind(e, r.documents)
	k := catalog.Key(w)
	if k == "" {
		k = "chat"
	}
	build := catalog.Blueprints()[k]
	if build == nil {
		return nil, fmt.Errorf("unknown blueprint %q", k)
	}
	return e, build(ctx, e)
}
func (r *Runtime) prepare(ctx context.Context, w workdata.Work) (runFixture, error) {
	if w.Resume != nil {
		if w.Resume.Cursor.Version == 0 {
			return runFixture{}, errors.New("missing cursor")
		}
		var f runFixture
		if json.Unmarshal(w.Resume.Records["test"], &f) == nil {
			return f, nil
		}
		return readTrace(w.Resume)
	}
	e, err := r.declare(ctx, w)
	if err != nil {
		return runFixture{}, err
	}
	return runFixture{Version: 1, System: system(e), Messages: append(e.Input.History, e.Input.Input...)}, nil
}
func (r *Runtime) until(ctx context.Context, w workdata.Work, f *runFixture, stop string) error {
	l := r.log.(*traceLog)
	l.MemoryLog = agent.MemoryLog{}
	l.last = *f
	l.stop = stop
	defer func() { l.stop = "" }()
	if w.ID == "" {
		w.ID = "fixture"
	}
	w.Resume = f.view()
	err := r.execute(ctx, w)
	if err == nil || errors.Is(err, errTraceBoundary) {
		*f = l.last
		return nil
	}
	return err
}
func (r *Runtime) executeTool(ctx context.Context, w workdata.Work, f *runFixture) error {
	return r.until(ctx, w, f, "tool")
}
func (r *Runtime) applyWorkInputs(ctx context.Context, w workdata.Work, f *runFixture) error {
	return r.until(ctx, w, f, "inbox")
}
func (r *Runtime) prepareCoordinatorSynthesis(ctx context.Context, w workdata.Work, f *runFixture) error {
	return r.until(ctx, w, f, "inbox")
}
func (r *Runtime) applyProcessResults(ctx context.Context, w workdata.Work, f *runFixture) error {
	if f.ToolInFlight != "" {
		return nil
	}
	return r.until(ctx, w, f, "inbox")
}
func (r *Runtime) modelRound(ctx context.Context, w workdata.Work, f *runFixture) (bool, error) {
	err := r.until(ctx, w, f, "model")
	return err == nil && len(f.Pending) == 0, err
}
func remainingModelRounds(f runFixture) int {
	return max(0, maxRounds+min(maxRounds, f.DiscoverySteps)+f.Extension-f.Rounds)
}

const browserMaxRounds = 16

func remainingWorkModelRounds(w workdata.Work, f runFixture) int {
	if w.DelegationRole == workdata.DelegationBrowser {
		return max(0, browserMaxRounds+f.Extension-f.Rounds)
	}
	return remainingModelRounds(f)
}
func snapshot(f runFixture) agent.Snapshot {
	v := f.view()
	if len(f.Uncertain) > 0 {
		v.Items = append(v.Items, agent.ToolResult("interrupted", 1, "unknown", ""))
	}
	return agent.Snapshot{Cursor: v.Cursor, Items: v.Items}
}
func missingBrowserReport(ctx context.Context, f runFixture) browserreportdata.Report {
	return roles.MissingBrowserReport(ctx, snapshot(f))
}
func browserReportHistory(f runFixture) []agent.Item { return roles.BrowserReportHistory(snapshot(f)) }

var delegationHandoff = roles.DelegationHandoff
var visibleEffects = agentrole.VisibleEffects

func summaryEvidence(f runFixture) []agent.Item    { return agentrole.SummaryEvidence(f.view().Items) }
func publicationHistory(f runFixture) []agent.Item { return roles.PublicationHistory(f.Messages) }
func coordinatorInstructions(ctx context.Context) string {
	return promptdata.Resolve(ctx, "delegation/coordinator")
}
func coordinatorSynthesisInstructions(ctx context.Context) string {
	return promptdata.Resolve(ctx, "delegation/coordinator-synthesis")
}
func delegationSynthesisInstructions(ctx context.Context) string {
	return promptdata.Resolve(ctx, "delegation/synthesis")
}
func onboardingPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "session/onboarding")
}
func scheduledPublicResearchPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "research/scheduled-public")
}
func dynamicAppTaskPrompt(ctx context.Context) string { return promptdata.Resolve(ctx, "app/task") }
