package assistant

import (
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"

	"slices"
	"testing"
	"time"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type registrationIndependentControl func(context.Context, workdata.Work, rttool.Call) (string, error)

func (f registrationIndependentControl) ExecModel(ctx context.Context, w workdata.Work, c rttool.Call) (string, error) {
	return f(ctx, w, c)
}
func (f registrationIndependentControl) ControlModel(ctx context.Context, w workdata.Work, c rttool.Call) (string, error) {
	return f(ctx, w, c)
}

type registrationIndependentRecoveryStore struct {
	workStore
	reply string
	found bool
}

func (s *registrationIndependentRecoveryStore) ProcessControlReply(context.Context, workdata.Work, rttool.Call) (string, bool, error) {
	return s.reply, s.found, nil
}
func TestRegistrationIndependentAgentPollBudgetAndUnknown(t *testing.T) {
	for _, name := range []string{"process.poll", "process.write"} {
		t.Run(name, func(t *testing.T) {
			s := &workStore{}
			w := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}
			invoked := false
			control := registrationIndependentControl(func(ctx context.Context, _ workdata.Work, c rttool.Call) (string, error) {
				invoked = true
				deadline, ok := ctx.Deadline()
				remaining := time.Until(deadline)
				want := 30 * time.Second
				if name == "process.poll" {
					want = 125 * time.Second
				}
				if !ok || remaining > want || remaining < want-time.Second {
					t.Errorf("tool budget %v want %v", remaining, want)
				}
				return "", errors.Join(execcontract.ErrOutcomeUnknown, context.DeadlineExceeded)
			})
			r := newTestRuntime(s, inference.Config{}, nil, nil, nil, nil, toolspkg.WithProcessControls(control))
			args := `{"session_id":"p"}`
			if name == "process.write" {
				args = `{"session_id":"p","data":""}`
			}
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: "c", Name: name}, Step: 1}
			cp := runFixture{Version: 1,
				System:           "independent",
				Rounds:           1,
				Pending:          []rttool.Call{call},
				Messages:         []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)},
				LoadedNamespaces: []string{"process"},
			}
			if e := r.executeTool(t.Context(), w, &cp); e != nil {
				t.Fatal(e)
			}
			if !invoked || !slices.Contains(cp.Uncertain, name) || cp.Messages[len(cp.Messages)-1].ToolOutcome != toolresult.ToolUnknown {
				t.Fatalf("unknown lost %+v", cp)
			}
		})
	}
}
func TestRegistrationIndependentAgentInterruptedRecovery(t *testing.T) {
	for _, found := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "persisted"}[found], func(t *testing.T) {
			s := &registrationIndependentRecoveryStore{reply: `{"status":"ok","sessionId":"p","bytesWritten":2,"eof":false}`, found: found}
			w := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}
			invoked := false
			r := newTestRuntime(s, inference.Config{}, nil, nil, nil, nil, toolspkg.WithProcessControls(registrationIndependentControl(func(context.Context, workdata.Work, rttool.Call) (string, error) { invoked = true; return "", nil })))
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p","data":"x"}`, ID: "c", Name: "process.write"}, Step: 1}
			cp := runFixture{Version: 1,
				System:           "independent",
				Rounds:           1,
				Pending:          []rttool.Call{call},
				Messages:         []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)},
				LoadedNamespaces: []string{"process"},
			}
			cp.BeginTool(call.ID, true)
			if e := r.executeTool(t.Context(), w, &cp); e != nil {
				t.Fatal(e)
			}
			want := toolresult.ToolUnknown
			if found {
				want = toolresult.ToolCompleted
			}
			last := cp.Messages[len(cp.Messages)-1]
			if invoked || last.ToolOutcome != want || (found && last.Text() != s.reply) {
				t.Fatal("unsafe interrupted replay", invoked, last)
			}
		})
	}
}
