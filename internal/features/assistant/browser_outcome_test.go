package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"github.com/dearsprout/sprout/internal/shared/dom"

	"context"
	"encoding/json"
	"errors"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/capabilities/browser"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"

	rttool "github.com/dearsprout/sprout/internal/runtime/tool"

	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

const outcomeBrowserAddress = "https://example.test"

type browserOutcomeFixture struct {
	browsercontract.Store
	browsercontract.Engine
	run      browsercontract.Run
	clicked  []string
	clickCtx error
}

func (f *browserOutcomeFixture) Launch(context.Context) (browsercontract.Engine, error) {
	return f, nil
}
func (f *browserOutcomeFixture) InspectAction(_ context.Context, a browsercontract.Action) (dom.PreparedTarget, error) {
	return dom.PreparedTarget{Ref: a.Ref, Signature: "fixture-target", PageURL: outcomeBrowserAddress,
		Evidence: dom.ActionEvidence{Operation: a.Kind, Tag: "button", Visible: true, Classification: "sensitive", Reason: "fixture_action"}}, nil
}
func (f *browserOutcomeFixture) SetApprovedOrigin(context.Context, string) error { return nil }
func (f *browserOutcomeFixture) CurrentURL(context.Context) (string, error) {
	return outcomeBrowserAddress, nil
}
func (f *browserOutcomeFixture) Navigate(context.Context, string) (browsercontract.Page, error) {
	return browsercontract.Page{URL: outcomeBrowserAddress, Title: "Private page title"}, nil
}
func (f *browserOutcomeFixture) Click(ctx context.Context, ref string) (browsercontract.Page, error) {
	f.clicked = append(f.clicked, ref)
	f.clickCtx = ctx.Err()
	return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, context.DeadlineExceeded)
}
func (f *browserOutcomeFixture) Tabs(context.Context) ([]browsercontract.Tab, error) {
	return []browsercontract.Tab{{ID: "t1", URL: outcomeBrowserAddress, Active: true}}, nil
}
func (f *browserOutcomeFixture) NewTab(context.Context, string, string) (browsercontract.Page, error) {
	return browsercontract.Page{}, nil
}
func (f *browserOutcomeFixture) SwitchTab(context.Context, string, string) (browsercontract.Page, error) {
	return browsercontract.Page{}, nil
}
func (f *browserOutcomeFixture) CloseTab(context.Context, string) (browsercontract.Page, error) {
	return browsercontract.Page{}, nil
}
func (f *browserOutcomeFixture) ExecuteStep(ctx context.Context, step browsercontract.Step, _ browsercontract.Grounder) (browsercontract.Page, error) {
	return f.Click(ctx, step.Ref)
}
func (f *browserOutcomeFixture) Close() {}

func (f *browserOutcomeFixture) BrowserRun(_ context.Context, session, id string) (browsercontract.Run, error) {
	if f.run.SessionID != session || f.run.ID != id {
		return browsercontract.Run{}, recorderr.ErrNotFound
	}
	return f.run, nil
}
func (f *browserOutcomeFixture) BrowserRuns(ctx context.Context, session string) ([]browsercontract.Run, error) {
	run, err := f.BrowserRun(ctx, session, f.run.ID)
	return []browsercontract.Run{run}, err
}
func (f *browserOutcomeFixture) CreateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	run.CreatedAt = time.Now()
	return f.UpdateBrowserRun(ctx, run)
}
func (f *browserOutcomeFixture) UpdateBrowserRun(_ context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	run.Revision++
	f.run = run
	return run, nil
}

type approvedOutcomeStore struct {
	*workStore
	afterApproval func() error
}

func (s approvedOutcomeStore) PrepareDispatch(ctx context.Context, work workdata.Work, _ permissions.Action, raw runagent.Checkpoint) (permissions.Authorization, error) {
	if err := s.recordTrace(ctx, work, project(raw, nil)); err != nil {
		return permissions.Authorization{}, err
	}
	if s.afterApproval != nil {
		if err := s.afterApproval(); err != nil {
			return permissions.Authorization{}, err
		}
	}
	return permissions.Authorization{Result: permissions.Allow}, nil
}

func TestBrowserInputOutcomeUnknownSurvivesModelFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"tab":"t1","intent":"Test operation","actions":[{"ref":"remaining","kind":"click"}]}`, ID: "click-1", Name: "browser.act"}}
	checkpoint, err := json.Marshal(runFixture{Version: 1,
		System:   "personal assistant",
		Rounds:   1,
		Pending:  []rttool.Call{call},
		Messages: []runagent.Item{runagent.Text("user", "Click the button"), runagent.Assistant("", []rttool.Call{call}...)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var modelRequests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelRequests.Add(1)
		var request struct {
			Messages []struct {
				Role, Content string
			}
		}
		if err := decodeModelFixture(r.Body, &request); err != nil || len(request.Messages) == 0 {
			t.Errorf("invalid model request: %v", err)
		} else if last := request.Messages[len(request.Messages)-1]; last.Role != "tool" ||
			!strings.Contains(last.Content, "inspect the page before retrying") {
			t.Errorf("model did not receive the uncertain outcome: %+v", last)
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer model.Close()
	store := &workStore{}
	runtime := newTestRuntime(approvedOutcomeStore{workStore: store}, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, manager, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(checkpoint)}}
	if err := runtime.execute(ctx, work); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fixture.clicked, []string{"remaining"}) || fixture.clickCtx != nil || modelRequests.Load() != 1 {
		t.Fatalf("click was skipped, canceled, or replayed: clicks=%v context=%v model requests=%d", fixture.clicked, fixture.clickCtx, modelRequests.Load())
	}
	if !slices.Equal(store.last.Uncertain, []string{call.Name}) || len(store.last.Effects) != 0 ||
		len(store.last.Pending) != 0 || store.last.ToolInFlight != "" {
		t.Fatalf("incorrect tool checkpoint: %+v", store.last)
	}
	if receipt := store.last.Messages[len(store.last.Messages)-1]; receipt.CallID() != call.ID || receipt.ToolOutcome != toolresult.ToolUnknown {
		t.Fatalf("uncertain tool checkpoint did not identify the outcome: %+v", receipt)
	}
	if store.failure == "" || !strings.Contains(store.result, "结果") {
		t.Fatalf("uncertain input was not reported to the user: %q (%q)", store.result, store.failure)
	}
}

func TestSkillRevocationAfterBrowserApprovalStopsDispatch(t *testing.T) {
	catalogue, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalogue)
	ctx, cancel := context.WithCancel(t.Context())
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"tab":"t1","intent":"Test operation","actions":[{"ref":"remaining","kind":"click"}]}`, ID: "click-1", Name: "browser.act"}}
	checkpoint, err := json.Marshal(runFixture{Version: 1,
		System:    "personal assistant",
		Rounds:    1,
		Pending:   []rttool.Call{call},
		Messages:  []runagent.Item{runagent.Text("user", "Click the button"), runagent.Assistant("", []rttool.Call{call}...)},
		SkillUses: map[string]string{grant.ID: grant.Version},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := approvedOutcomeStore{workStore: &workStore{}, afterApproval: func() error {
		return revokeDispatchSkill(ctx, catalogue, grant)
	}}
	runtime := newTestRuntime(store, inference.Config{}, catalogue, nil, manager, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(checkpoint)}}
	if err := runtime.execute(ctx, work); err != nil {
		t.Fatal(err)
	}
	if len(fixture.clicked) != 0 || store.failure != skills.ErrUnavailable.Error() || store.last.ToolInFlight != "" ||
		len(store.last.Pending) != 0 || len(store.last.Effects) != 0 || len(store.last.Uncertain) != 0 {
		t.Fatalf("revoked browser action reached dispatch: %v, failure=%q, checkpoint=%+v", fixture.clicked, store.failure, store.last)
	}
	if receipt := store.last.Messages[len(store.last.Messages)-1]; receipt.CallID() != call.ID ||
		!strings.Contains(receipt.Text(), "was not dispatched") {
		t.Fatalf("browser action did not record a non-dispatch receipt: %+v", receipt)
	}
}

func TestAssistantBrowserManagementListsWindowMetadataWithoutTakeoverTool(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	opened, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress)
	if err != nil || opened.Run.URL == "" || opened.Run.Title == "" {
		t.Fatalf("fixture did not have page details: %+v, %v", opened.Run, err)
	}
	runtime := newTestRuntime(&workStore{}, inference.Config{}, nil, nil, manager, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}
	result := invoke(runtime.tools, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"action":"list"}`, Name: "browser.manage_windows"}})
	var windows struct {
		Windows []struct {
			TaskID     string `json:"task_id"`
			URL, Title string
		}
	}
	if err := json.Unmarshal([]byte(result), &windows); err != nil || len(windows.Windows) != 1 ||
		windows.Windows[0].URL != opened.Run.URL || windows.Windows[0].Title != opened.Run.Title {
		t.Fatalf("browser list incorrectly projected its run: %s", result)
	}
	result = invoke(runtime.tools, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"window","text":"Sign in"}`, Name: "browser.request_takeover"}})
	if !strings.Contains(result, "unavailable") {
		t.Fatal("removed takeover tool was accepted", result)
	}

	stored, err := manager.Get(ctx, "s", "window")
	if err != nil || stored.URL != opened.Run.URL || stored.Title != opened.Run.Title {
		t.Fatalf("user-visible snapshot lost page details: %+v, %v", stored, err)
	}
}

type staleBrowserInspector struct{ *browser.Manager }

func (s staleBrowserInspector) InspectAction(context.Context, string, string, browsercontract.Action) (dom.PreparedTarget, error) {
	return dom.PreparedTarget{}, browsercontract.ErrStale
}

func TestBrowserPreflightStaleReferenceBecomesModelToolResult(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"tab":"t1","intent":"Test operation","actions":[{"ref":"old","text":"weather","kind":"fill"}]}`, ID: "stale-1", Name: "browser.act"}}
	cp := runFixture{Version: 1,
		System:   "assistant",
		Rounds:   1,
		Pending:  []rttool.Call{call},
		Messages: []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)},
	}
	store := &workStore{}
	runtime := newTestRuntime(approvedOutcomeStore{workStore: store}, inference.Config{}, nil, nil, staleBrowserInspector{manager}, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}
	if err := runtime.executeTool(ctx, work, &cp); err != nil {
		t.Fatalf("preflight escaped to worker retry: %v", err)
	}
	if len(cp.Pending) != 0 || len(cp.Messages) == 0 {
		t.Fatal(cp)
	}
	last := cp.Messages[len(cp.Messages)-1]
	if last.ToolOutcome != toolresult.ToolNotDispatched || !strings.Contains(last.Text(), "browser.observe") {
		t.Fatalf("missing actionable recovery: %+v", last)
	}
	if len(fixture.clicked) != 0 {
		t.Fatal("stale input dispatched")
	}
}

func TestBrowserTabLinkPreflightReceivesDurableObservation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []toolresult.Outcome{toolresult.ToolCompleted, toolresult.ToolFailed} {
		t.Run(string(outcome), func(t *testing.T) {
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"kind":"open","tab":"t1","ref":"observed-link"}`, ID: "open-link", Name: "browser.manage_tabs"}}
			cp := runFixture{Version: 1, System: "assistant", Rounds: 2, Pending: []rttool.Call{call}, Messages: []runagent.Item{
				runagent.ToolResult("", 0, outcome, `{"page":{"elements":[{"ref":"observed-link","href":"https://example.test/article"}]}}`),
				runagent.Assistant("", []rttool.Call{call}...),
			}}
			reached := false
			stop := errors.New("fixture stops before dispatch")
			store := approvedOutcomeStore{workStore: &workStore{}, afterApproval: func() error { reached = true; return stop }}
			runtime := newTestRuntime(store, inference.Config{}, nil, nil, manager, nil)
			work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}
			err := runtime.executeTool(ctx, work, &cp)
			if outcome == toolresult.ToolCompleted {
				if !reached || !errors.Is(err, stop) {
					t.Fatalf("observed link failed preflight: reached=%v err=%v messages=%+v", reached, err, cp.Messages)
				}
			} else if reached || err != nil || cp.Messages[len(cp.Messages)-1].ToolOutcome != toolresult.ToolNotDispatched {
				t.Fatalf("failed observation authorized: %v %v", reached, err)
			}
		})
	}
}
