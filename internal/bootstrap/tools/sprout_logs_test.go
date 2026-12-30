package tools

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"

	p "github.com/dearsprout/sprout/internal/features/process/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type logFixture struct {
	err   error
	calls int
	q     p.LogQuery
}

func (f *logFixture) Read(_ context.Context, q p.LogQuery) (p.LogPage, error) {
	f.calls++
	f.q = q
	return p.LogPage{}, f.err
}
func TestLogsForegroundOnly(t *testing.T) {
	f := new(logFixture)
	r := New(nil, nil, nil, nil, nil, nil, WithServiceLogs(f))
	call := tool.Call{ToolCall: llm.ToolCall{Name: "sprout.read_logs", ID: "logs", Arguments: `{"recent":"2h","keyword":"voice audio stats","source":"daemon","level":"info","limit":15}`}}
	for _, s := range []w.Submission{{Kind: "chat"}, {Kind: "chat", DeviceBinding: w.DeviceBinding{VoiceCallID: "v"}}, {Kind: "chat", Scheduled: true}, {Kind: "chat", BackgroundSilent: true}, {Kind: "subagent", DelegationRecipientID: "p"}, {Kind: "chat", DelegationContinuation: true}} {
		work := w.Work{Submission: s}
		before := f.calls
		if s.InteractiveChat() {
			if _, needs, err := r.ApprovalFor(t.Context(), work, 1, call); err != nil || needs || r.HasEffect(call) {
				t.Fatal("unexpected approval", err)
			}
		}
		got := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
		if (got.Outcome == toolresult.ToolCompleted) != s.InteractiveChat() || (f.calls == before+1) != s.InteractiveChat() {
			t.Fatal(s, got)
		}
	}
	if f.calls != 2 || f.q.Limit != 15 || f.q.Keyword != "voice audio stats" || f.q.End.Sub(f.q.Start) != 2*time.Hour || f.q.Level != "INFO" {
		t.Fatal(f)
	}
	call.Arguments = `{"recent":"2h","end":"malformed"}`
	help := r.ExecuteAuthorized(t.Context(), w.Work{Submission: w.Submission{Kind: "chat"}}, call, permissions.Action{}).Content
	if !strings.Contains(help, "只传") || !strings.Contains(help, "去掉 recent") || !strings.Contains(help, "start") || !strings.Contains(help, "end") {
		t.Fatal(help)
	}
	for _, bad := range []string{`{"path":"other"}`, `{"limit":201}`, `{"recent":"1h","start":"2026-01-02T00:00:00Z"}`, `{"source":"other"}`} {
		call.Arguments = bad
		if r.ExecuteAuthorized(t.Context(), w.Work{Submission: w.Submission{Kind: "chat"}}, call, permissions.Action{}).Outcome == toolresult.ToolCompleted {
			t.Fatal(bad)
		}
	}
}

func TestLogsMissingDaemonAndProtectedPath(t *testing.T) {
	f := new(logFixture)
	r := New(nil, nil, nil, nil, nil, nil, WithServiceLogs(f))
	work := w.Work{Submission: w.Submission{Kind: "chat"}}
	call := tool.Call{ToolCall: llm.ToolCall{Name: "sprout.read_logs", ID: "logs", Arguments: "{}"}}
	for cause, want := range map[error]string{fs.ErrNotExist: "没有找到运行日志文件", fs.ErrPermission: "路径受保护"} {
		f.err = &fs.PathError{Op: "open", Path: "/private/fixture", Err: cause}
		got := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
		if got.Outcome != toolresult.ToolFailed || !strings.Contains(got.Content, want) || strings.Contains(got.Content, "fixture") {
			t.Fatal(got)
		}
	}
}
