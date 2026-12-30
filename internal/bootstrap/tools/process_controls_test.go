package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type processControlFunc func(context.Context, workdata.Work, rttool.Call) (string, error)

func (f processControlFunc) ExecModel(ctx context.Context, w workdata.Work, c rttool.Call) (string, error) {
	return f(ctx, w, c)
}
func (f processControlFunc) ControlModel(c context.Context, w workdata.Work, call rttool.Call) (string, error) {
	return f(c, w, call)
}

func TestProcessRegistrationDiscoveryAndScope(t *testing.T) {
	calls := 0
	service := processControlFunc(func(_ context.Context, w workdata.Work, c rttool.Call) (string, error) {
		calls++
		if c.Name != "process.write" || c.Arguments != `{"session_id":"p","data":"  \n"}` {
			t.Fatal("rewritten durable call", c)
		}
		return `{"status":"ok","sessionId":"p","bytesWritten":3,"eof":false}`, nil
	})
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}
	base := New(nil, nil, nil, nil, nil, nil)
	r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(service))
	count := func(r *Registry, w workdata.Work) int {
		n := 0
		for _, s := range r.Specs(t.Context(), w) {
			if strings.HasPrefix(s.Name, "process.") {
				n++
			}
		}
		return n
	}
	if count(base, work) != 0 || count(r, work) != 8 {
		t.Fatal("registration availability")
	}
	if !r.initialOnly(r.DeferredSpecs(t.Context(), work, nil)) {
		t.Fatal("eager process schemas")
	}
	loaded := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["process"]}`, ID: "load", Name: discovery.LoadToolNamespace}})
	if !strings.HasPrefix(loaded, "Loaded 1 namespace(s) with 8 function(s).") || !strings.Contains(loaded, "process.send_keys") {
		t.Fatal(loaded)
	}
	for _, submission := range []workdata.Submission{{Kind: "chat", BackgroundSilent: true}, {Kind: "chat", DeviceBinding: workdata.DeviceBinding{VoiceCallID: "test"}, DelegationContinuation: true}, {Kind: "subagent"}, {Kind: "chat", Scheduled: true}, {Kind: "research"}, {Kind: "subagent", DelegationRole: workdata.DelegationBrowser}, {Kind: "subagent", DelegationContinuation: true}, {Kind: "chat", OnboardingPhase: "tour"}} {
		w := workdata.Work{Submission: submission}
		if count(r, w) != 0 {
			t.Fatal("role exposed process", w)
		}
		if got := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p","data":"x"}`, ID: "c", Name: "process.write"}}, permissions.Action{}); got.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(got)
		}
	}
	got := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p","data":"  \n"}`, ID: "c", Name: "process.write"}}, permissions.Action{})
	if got.Outcome != toolresult.ToolCompleted || got.Content != `{"status":"ok","sessionId":"p","bytesWritten":3,"eof":false}` || calls != 1 {
		t.Fatal(got, calls)
	}
	for _, spec := range r.DeferredSpecs(t.Context(), work, nil) {
		if spec.Name == "process.exec" {
			return
		}
	}
	t.Fatal("process.exec missing from initial interactive tools")
}

func TestProcessRegistrationErrorsAndFields(t *testing.T) {
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	for _, err := range []error{execcontract.ErrOutcomeUnknown, errors.Join(execcontract.ErrOutcomeUnknown, errors.New("internal pathname /secret")), execcontract.ErrCompletionQueued, execcontract.ErrInputClosed} {
		r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) { return "", err })))
		got := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p"}`, ID: "c", Name: "process.poll"}}, permissions.Action{})
		if (got.Outcome == toolresult.ToolUnknown) != errors.Is(err, execcontract.ErrOutcomeUnknown) || strings.Contains(got.Content, "/secret") {
			t.Fatal(got)
		}
	}
	r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) { return `{}`, nil })))
	for _, tc := range []struct{ Name, args string }{{"process.write", `{"session_id":"p"}`}, {"process.write", `{"session_id":"p","data":null}`}, {"process.poll", `{"session_id":"p","timeout":1.2}`}, {"process.list", `{"agent_id":"x"}`}} {
		if got := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: tc.args, ID: "c", Name: tc.Name}}, permissions.Action{}); got.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(got)
		}
	}
	specs := r.Specs(t.Context(), w)
	for _, spec := range specs {
		if spec.Name == "process.write" {
			raw, _ := json.Marshal(spec.Parameters)
			if !strings.Contains(string(raw), "Raw text to write to the session") {
				t.Fatal("lost parameter description", string(raw))
			}
		}
	}
}

func TestProcessCanonicalNamesUseSameEntryWithoutRewrite(t *testing.T) {
	for _, name := range []string{"process.write"} {
		seen := ""
		r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(_ context.Context, _ workdata.Work, c rttool.Call) (string, error) {
			seen = c.Name
			return `{"status":"ok"}`, nil
		})))
		w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
		if !r.HasEffect(rttool.Call{ToolCall: llm.ToolCall{Name: name}}) || r.Entries.Get(name).Namespace() != "process" {
			t.Fatal("canonical classification", name)
		}
		got := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p","data":""}`, ID: "c", Name: name}}, permissions.Action{})
		if got.Outcome != toolresult.ToolCompleted || seen != name {
			t.Fatal("canonical call rewritten or hidden", got, seen)
		}
		seen = ""
		old := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"session_id":"p","data":""}`, ID: "old", Name: "process_write"}}, permissions.Action{})
		if old.Outcome != toolresult.ToolNotDispatched || seen != "" {
			t.Fatal("old spelling dispatched", old, seen)
		}
	}
}

func TestExecLengthAndApprovalBinding(t *testing.T) {
	calls := 0
	r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) {
		calls++
		return "{}", nil
	})))
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	makeCall := func(raw, dir string) rttool.Call {
		args, _ := json.Marshal(map[string]string{"command": raw, "workdir": dir})
		return rttool.Call{ToolCall: llm.ToolCall{ID: "cmd", Name: "process.exec", Arguments: string(args)}, Step: 3}
	}
	raw, dir := strings.Repeat("&", 32768), strings.Repeat("<", 4096)
	c := makeCall(raw, dir)
	a, required, err := r.ApprovalFor(t.Context(), w, c.Step, c)
	if err != nil || !required || a.Summary != raw || a.Arguments != c.Arguments || a.ExecReview.Automatic {
		t.Fatal("escaped command or workdir lost before review", err)
	}
	a.Approval = &permissions.ApprovalFact{ID: "ok", Decision: permissions.AllowOnce, Action: "process.exec"}
	for _, changed := range []rttool.Call{makeCall(raw[:32767]+"x", dir), makeCall(raw, dir[:4095]+"x")} {
		if r.ExecuteAuthorized(t.Context(), w, changed, a).Outcome != toolresult.ToolNotDispatched {
			t.Fatal("dispatch accepted a changed last byte")
		}
	}
	if r.ExecuteAuthorized(t.Context(), w, c, a).Outcome != toolresult.ToolCompleted || calls != 1 {
		t.Fatal("boundary invocation did not dispatch exactly once")
	}
	for _, tc := range []struct {
		command, workdir string
		want             []string
	}{
		{raw + "x", dir, []string{"命令过长", "32768", "file.write", "工作区文件"}},
		{strings.Repeat("x", 100000), "", []string{"命令过长", "file.write"}},
		{raw, dir + "x", []string{"工作目录过长", "4096"}},
	} {
		_, _, err := r.ApprovalFor(t.Context(), w, c.Step, makeCall(tc.command, tc.workdir))
		for _, part := range tc.want {
			if err == nil || !strings.Contains(err.Error(), part) || strings.Contains(err.Error(), "不能为空") {
				t.Errorf("expected %q in length error, got %v", part, err)
			}
		}
	}
}

func TestExecRequiresExactApproval(t *testing.T) {
	calls := 0
	r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) { calls++; return "{}", nil })))
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	c := rttool.Call{ToolCall: llm.ToolCall{ID: "cmd", Name: "process.exec", Arguments: `{"command":"df -h /"}`}, Step: 3}
	a, required, err := r.ApprovalFor(t.Context(), w, c.Step, c)
	if err != nil || !required || a.Category != permissions.Exec || a.Summary != "df -h /" || a.ExecReview.Scope != "workspace" || a.ExecReview.State != "print free disk space" || !a.Sensitive {
		t.Fatal(a, err)
	}
	shell := c
	shell.Arguments = `{"command":"ls /opt | head"}`
	pending, _, err := r.ApprovalFor(t.Context(), w, c.Step, shell)
	if err != nil || pending.ExecReview.Automatic || r.ExecuteAuthorized(t.Context(), w, shell, pending).Outcome != toolresult.ToolNotDispatched {
		t.Fatal("shell admitted before review")
	}
	altered := a
	altered.ModelReviewID = "review"
	altered.ExecReview.Scope = "shell"
	if got := r.ExecuteAuthorized(t.Context(), w, c, altered); got.Outcome != toolresult.ToolNotDispatched {
		t.Fatal("mismatched model review scope accepted")
	}
	altered.ExecReview = permissions.ExecReview{Scope: "workspace", State: "print text"}
	if got := r.ExecuteAuthorized(t.Context(), w, c, altered); got.Outcome != toolresult.ToolNotDispatched {
		t.Fatal("mismatched model review description accepted")
	}
	a.Approval = &permissions.ApprovalFact{ID: "ok", Decision: permissions.AllowOnce, Action: "process.exec"}
	other := c
	other.Arguments = `{"command":"touch file"}`
	if got := r.ExecuteAuthorized(t.Context(), w, other, a); got.Outcome != toolresult.ToolNotDispatched {
		t.Fatal("changed command dispatched")
	}
	for _, args := range []string{`{"command":""}`, `{"command":"ls\u0000"}`, `{"command":"df","env":{"PATH":"/tmp"}}`, `{"command":"df","background":true}`, `{"command":"df","yield_ms":-1}`} {
		other.Arguments = args
		if _, needs, err := r.ApprovalFor(t.Context(), w, c.Step, other); needs && err == nil {
			t.Error("offered invalid command", args)
		}
	}
	if got := r.ExecuteAuthorized(t.Context(), w, c, a); got.Outcome != toolresult.ToolCompleted || calls != 1 {
		t.Fatal(got, calls)
	}
}
