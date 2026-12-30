// Package production declares the tools and submission contract of an editorial role.
package production

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	runtime "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"

	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

var (
	ErrBudget    = runagent.ErrBudget
	ErrContract  = runagent.ErrContract
	ErrUncertain = runagent.ErrUncertain
)

type Production struct {
	Entry        runagent.Entry
	Template     runagent.Agent
	Records      Records
	Lease        job.Lease
	Log          runagent.RunLog
	Observe      func(runtime.StepObservation)
	StageTimeout time.Duration
}

func (r Production) runID(id string) string {
	if r.Lease.JobID == "" {
		return id
	}
	return r.Lease.JobID + "/" + id
}

func Blueprint(a runagent.Agent, d Definition) (runagent.Agent, error) {
	if d.ID == "" || d.Role == "" || d.System == "" || !json.Valid(d.Input) || d.MaxAttempts < 1 || d.MaxCalls < 0 || d.Timeout <= 0 || d.MaxCompletionErrors < 0 || (a.Model.Runtime == "" || a.Model.Runtime == "builtin") && !d.Thinking.Valid() || d.Validate == nil {
		return a, ErrContract
	}
	a.Dynamic = nil
	a.ID, a.Contract = d.Role, definitionKey(d)
	outside := a.Model.Runtime != "" && a.Model.Runtime != "builtin"
	if !outside {
		a.Model.Ref, a.Model.Thinking = d.Model, d.Thinking
	}
	a.Model.Timeout = d.Timeout
	if a.Model.Ref == "" {
		a.Model.Ref = "default"
	}
	a.Prompts = append(slices.Clone(a.Prompts), prompt.Block{Body: d.System})
	a.Budget = runagent.Budget{MaxSteps: d.MaxAttempts, MaxAttempts: d.MaxAttempts, MaxToolCalls: d.MaxCalls, ReserveLast: true, Retries: d.RecoveryPolicy, Notices: d.RecoveryInstructions, MaxCorrections: d.MaxCompletionErrors}
	reg := tool.NewRegistry()
	a.Registry = reg
	grants := a.Tools
	a.Tools = nil
	terminal := d.TerminalTool == ""
	for _, t := range d.Tools {
		spec := t.Schema
		if t.Run == nil && spec.Name != d.TerminalTool {
			return a, ErrContract
		}
		if len(grants) > 0 && !permitted(grants, spec.Name) {
			return a, ErrContract
		}
		if len(spec.Parameters) == 0 {
			spec.Parameters = json.RawMessage("{}")
		}
		if spec.Name == d.TerminalTool {
			terminal = true
		}
		if outside || !d.DeferSubmission || spec.Name != d.TerminalTool {
			a.Tools = append(a.Tools, spec.Name)
		}
		if err := reg.Register(tool.Definition{Tool: spec, Version: a.Contract, Timeout: d.Timeout, Limit: 512 << 10,
			Annotations: tool.Annotations{ReadOnly: t.ReadOnly, Idempotent: t.ReplaySafe, Destructive: !t.ReplaySafe},
			Handler:     tool.TextHandler(t.Run, 512<<10, ErrContract, ErrBudget),
		}); err != nil {
			return a, err
		}
	}
	if !terminal {
		return a, ErrContract
	}
	a.Authorize = append(slices.Clone(a.Authorize), func(ctx context.Context, v tool.Action) (hook.Decision, error) {
		if v.Name == d.TerminalTool || !permitted(a.Tools, v.Name) {
			return hook.Decision{Verdict: hook.Deny}, nil
		}
		return hook.Decision{Verdict: hook.Allow}, nil
	})
	f := &runagent.FinalPolicy{Prompts: append(append([]prompt.Block{}, a.Prompts...), prompt.Block{Body: d.FinalInstruction}), Attempts: d.MaxAttempts}
	if d.TerminalTool != "" {
		f.Tools = []string{d.TerminalTool}
		if d.SubmissionTurn > 0 {
			a.Budget.MaxSteps = min(d.SubmissionTurn, d.MaxAttempts)
			f.Project = func(_ context.Context, s runagent.Snapshot) ([]runagent.Item, error) {
				return append(s.Items, runagent.Text("user", d.FinalInstruction)), nil
			}
		}
	}
	if outside && d.FinalInstruction != "" {
		// One external turn can contain many tool calls. Its submission must
		// be visible before the built-in reserved step would have started.
		a.Prompts = append(a.Prompts, prompt.Block{Body: strings.TrimSpace(d.DeliveryNotice + "\n" + d.FinalInstruction)})
	}
	a.Output = &runagent.OutputSpec{TerminalTool: d.TerminalTool, Final: f, Validate: func(ctx context.Context, v runagent.Item) (runagent.Validation, error) {
		calls := v.Calls()
		if d.TerminalTool != "" && (len(calls) != 1 || calls[0].Name != d.TerminalTool) {
			hint, _ := json.Marshal(map[string]string{"error": "expected_single_tool_call", "tool": d.TerminalTool})
			return d.reject(ctx, v, hint), nil
		}
		result, err := d.Validate(v)
		if err != nil || !json.Valid(result) || len(calls) > 1 {
			return d.reject(ctx, v, completionFeedback(err)), nil
		}
		return runagent.Validation{Structured: result}, nil
	}}
	return a, nil
}
func permitted(names []string, name string) bool {
	for _, p := range names {
		if p == "*" || hook.Match(p, name) {
			return true
		}
	}
	return false
}
func (r Production) Run(ctx context.Context, d Definition) (json.RawMessage, error) {
	a, err := Blueprint(r.Template, d)
	if err != nil {
		return nil, err
	}
	in := runagent.RunInput{RunID: r.runID(d.ID), Lease: r.Lease, Volatile: r.Log == nil || r.Lease.JobID == "" && isLocal(r.Log), History: d.SeedHistory, Input: []runagent.Item{runagent.Text("user", string(d.Input))}}
	var sink runagent.EventSink
	if r.Observe != nil {
		sink = func(e runagent.Event) error {
			if e.Metric != nil {
				r.Observe(*e.Metric)
			}
			return nil
		}
	}
	// The stage clock bounds execution. Session settlement still requires
	// the live parent context and lease after a stage deadline.
	if r.StageTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.StageTimeout)
		defer cancel()
	}
	res, err := r.Entry(ctx, &a, in, sink)
	var rejection *runagent.OutputError
	if errors.As(err, &rejection) {
		return nil, &CompletionError{Feedback: json.RawMessage(rejection.Hint)}
	}
	return res.Structured, err
}

func isLocal(log runagent.RunLog) bool { _, ok := log.(*runagent.MemoryLog); return ok }
