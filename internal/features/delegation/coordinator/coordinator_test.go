package coordinator

import (
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"
	"strings"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

type policy struct{}

func (policy) Prepare(p workdata.Work, in workdata.Submission, _ *workdata.Work) (workdata.Submission, error) {
	in.DelegationRecipientID = p.ID
	return in, nil
}
func (policy) Owns(p, c workdata.Work) bool      { return p.ID == c.DelegationRecipientID }
func (policy) DirectChildren(workdata.Work) bool { return true }
func (policy) SendAllowed(p, c workdata.Work) error {
	if !(policy{}).Owns(p, c) {
		return recorderr.ErrNotFound
	}
	return nil
}
func (policy) InputAllowed(p, c workdata.Work) error                  { return (policy{}).SendAllowed(p, c) }
func (policy) Input(p, c workdata.Work) ([]string, error)             { return nil, (policy{}).SendAllowed(p, c) }
func (policy) Wait(workdata.Work, runagent.Checkpoint) (int64, error) { return 0, nil }
func (policy) Child(workdata.Work) bool                               { return true }

type memory struct {
	child            workdata.Work
	submitted        []workdata.Submission
	appended, closed int
}

func (m *memory) WorkByID(_ context.Context, scope, id string) (workdata.Work, error) {
	if m.child.ID != id || m.child.ScopeID() != scope {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	return m.child, nil
}
func (m *memory) SubmitDelegatedWork(_ context.Context, p workdata.Work, in workdata.Submission, prepare delegationdata.Prepare) (workdata.Work, error) {
	prepared, err := prepare(p, &m.child)
	if err != nil {
		return workdata.Work{}, err
	}
	m.submitted = append(m.submitted, prepared)
	return workdata.Work{Submission: prepared}, nil
}
func (m *memory) SendDelegatedInput(_ context.Context, p workdata.Work, _, _, _ string, check delegationdata.InputPolicy) (workdata.Work, error) {
	if err := check.Authorize(p, m.child); err != nil {
		return workdata.Work{}, err
	}
	if Settled(m.child.State) {
		prepared, err := check.Resume(p, &m.child)
		if err != nil {
			return workdata.Work{}, err
		}
		m.submitted = append(m.submitted, prepared)
		return workdata.Work{Submission: prepared}, nil
	}
	m.appended++
	return m.child, nil
}
func (m *memory) RecoverDelegatedInput(_ context.Context, p workdata.Work, _, _, _ string, check delegationdata.Ownership) (workdata.Work, bool, error) {
	return m.child, true, check(p, m.child)
}
func (m *memory) CancelDelegatedWork(_ context.Context, p workdata.Work, _ string, check delegationdata.Ownership) error {
	if err := check(p, m.child); err != nil {
		return err
	}
	m.closed++
	return nil
}

func TestSendUsesSameWorkUntilCompletedAndRecoveryDoesNotDispatch(t *testing.T) {
	parent := workdata.Work{Submission: workdata.Submission{ID: "parent", Kind: "root"}.InScope("one")}
	store := &memory{child: workdata.Work{Submission: workdata.Submission{ID: "child", Kind: "subagent", DelegationRecipientID: "parent"}.InScope("one"), Work: job.Work[workdata.Resume]{State: "running"}}}
	selected := 0
	c := Coordinator{Store: store, Policy: policy{}, SelectModel: func(context.Context, string) (string, error) { selected++; return "worker", nil }}
	got, err := c.Send(t.Context(), parent, "child", "effect", "followup")
	if err != nil || got.ID != "child" || store.appended != 1 || len(store.submitted) != 0 || selected != 0 {
		t.Fatalf("running input: %+v %v", got, err)
	}
	_, found, err := c.Recover(t.Context(), parent, "effect", "child", "", "followup", true)
	if err != nil || !found || store.appended != 1 || selected != 0 {
		t.Fatal("recovery repeated side effect", err)
	}
	store.child.State = "completed"
	got, err = c.Send(t.Context(), parent, "child", "next", "followup")
	if err != nil || got.ParentID != "child" || got.DelegationRecipientID != "parent" || got.ID != "next" || selected != 1 || len(store.submitted) != 1 {
		t.Fatalf("followup lineage: %+v %v", got, err)
	}
	// A sibling coordinator and another scope cannot mutate the child.
	for _, foreign := range []workdata.Work{{Submission: workdata.Submission{ID: "sibling"}.InScope("one")}, {Submission: workdata.Submission{ID: "parent"}.InScope("other")}} {
		if err := c.Close(t.Context(), foreign, "child"); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("scope", err)
		}
	}
	if store.closed != 0 {
		t.Fatal("foreign cancellation dispatched")
	}
	if err := c.Close(t.Context(), parent, "child"); err != nil || store.closed != 1 {
		t.Fatal(err)
	}
}

type readerOnly struct{ Reader }

func TestMissingDurablePortDoesNotFallBackToOrdinarySubmit(t *testing.T) {
	c := Coordinator{Store: readerOnly{}, Policy: policy{}}
	_, err := c.Spawn(t.Context(), workdata.Work{}, workdata.Submission{})
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
}

type taskStore struct {
	*memory
	tasks []delegationdata.TaskRecord
}

func (s taskStore) DelegationTasks(context.Context, delegationdata.TaskQuery) ([]delegationdata.TaskRecord, error) {
	return s.tasks, nil
}

func TestTaskSummariesPreserveWaitsAndOmitInternalFields(t *testing.T) {
	brief := strings.Repeat("核", 200)
	for _, tc := range []struct {
		task                    delegationdata.TaskRecord
		state, summary, failure string
	}{
		{delegationdata.TaskRecord{State: "completed", Result: brief + "🌱\n\n第二段"}, "completed", brief, ""},
		{delegationdata.TaskRecord{State: "completed", Result: `{"urls":["https://example.org"],"key":"private"}`}, "completed", "", ""},
		{delegationdata.TaskRecord{State: "failed", Error: brief + "内部错误\n\n更多信息"}, "failed", "", brief},
		{delegationdata.TaskRecord{State: "failed", Error: "登录失败 password=hidden"}, "failed", "", "登录失败 password=[redacted]"},
		{delegationdata.TaskRecord{Role: workdata.DelegationAppBuilder, State: "completed", Result: `{"status":"needs_user_input","summary":"请确认标题","question":"待确认的问题"}`}, "needs_input", "请确认标题", ""},
		{delegationdata.TaskRecord{Role: workdata.DelegationBrowser, State: "failed", Error: "browser_report_blocked", Result: `{"status":"blocked","summary":"未能访问网页"}`}, "blocked", "未能访问网页", ""},
		{delegationdata.TaskRecord{State: "running", Phase: "waiting_browser"}, "needs_input", "", ""},
		{delegationdata.TaskRecord{State: "running", Phase: "waiting_process"}, "waiting_process", "", ""},
	} {
		tc.task.Title = "核验 password=hidden"
		c := Coordinator{Store: taskStore{tasks: []delegationdata.TaskRecord{tc.task}}, Policy: policy{}}
		rows, err := c.List(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "caller", SessionID: "session"}})
		if err != nil || len(rows) != 1 || strings.Contains(rows[0].Title, "hidden") || rows[0].State != tc.state || rows[0].Summary != tc.summary || rows[0].Error != tc.failure {
			t.Fatal(rows, err)
		}
	}
}
