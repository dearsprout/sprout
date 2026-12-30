package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/externaltest"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func fixture(t *testing.T, mode string) Driver {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, key := range []string{"TEST_SECRET", "SPROUT_HOME", "QODER_PERSONAL_ACCESS_TOKEN", "GEMINI_API_KEY"} {
		t.Setenv(key, "not-for-child")
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Driver{Path: path, Home: filepath.Join(t.TempDir(), mode), Profile: Qoder}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func open(t *testing.T, d Driver, s external.ThreadSpec) external.Thread {
	t.Helper()
	th, err := d.Open(t.Context(), s)
	must(t, err)
	t.Cleanup(func() { th.Close() })
	return th
}
func turn(t *testing.T, th external.Thread, in external.Input) []external.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ch, err := th.Prompt(ctx, in)
	must(t, err)
	var events []external.Event
	for e := range ch {
		events = append(events, e)
	}
	if ctx.Err() != nil || len(events) == 0 {
		t.Fatal("no events", ctx.Err())
	}
	return events
}
func TestStreamAndScope(t *testing.T) {
	d := fixture(t, "stream")
	th := open(t, d, external.ThreadSpec{Model: "second", System: "prefix", Thinking: "low", Tools: external.Endpoint{URL: "http://127.0.0.1:1/mcp", Token: "not-in-argv"}})
	if th.Steer(t.Context(), external.Input{}) != external.ErrSteerUnsupported {
		t.Fatal("steer")
	}
	for range 2 {
		events := turn(t, th, external.Input{Messages: []llm.Message{llm.Text("user", "question"), llm.Text("user", "clock")}, Instruction: "clock", Schema: json.RawMessage(`{"type":"object"}`)})
		if len(events) != 6 || events[0].Kind != external.ReasoningDone || events[1].Text != "one" || events[2].Text != "two" || events[3].Usage.CachedInputTokens != 8 || events[4].Kind != external.MessageDone || events[5].Kind != external.TurnDone {
			t.Fatal(events)
		}
	}
}

// Glued text would corrupt both the chat and a structured final answer.
func TestToolSeparatesMessages(t *testing.T) {
	th := open(t, fixture(t, "boundary"), external.ThreadSpec{Model: "primary"})
	var got strings.Builder
	for _, e := range turn(t, th, external.Input{Messages: []llm.Message{llm.Text("user", "question")}}) {
		got.WriteString(string(e.Kind) + ":" + e.Text + " ")
	}
	if want := "text_delta:before message_done: text_delta:after message_done: turn_done: "; got.String() != want {
		t.Fatal(got.String())
	}
}

func TestPermission(t *testing.T) {
	d := fixture(t, "permission")
	th := open(t, d, external.ThreadSpec{Model: "primary"})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ch, err := th.Prompt(ctx, external.Input{})
	must(t, err)
	for _, decision := range []external.Decision{external.AllowOnce, external.Deny} {
		e := <-ch
		if e.Kind != external.Permission || e.Operation.Name != "acp.execute" || string(e.Operation.Arguments) != `{"command":"example"}` {
			t.Fatal(e)
		}
		must(t, th.Answer(ctx, e.RequestID, decision))
		if th.Answer(ctx, e.RequestID, external.AllowOnce) == nil {
			t.Fatal("reused request")
		}
	}
	if (<-ch).Kind != external.TurnDone {
		t.Fatal("wrong permission response")
	}
}
func TestResumeAndDelete(t *testing.T) {
	for _, mode := range []string{"load", "resume", "missing"} {
		t.Run(mode, func(t *testing.T) {
			d := fixture(t, mode)
			s := external.ThreadSpec{Model: "primary"}
			th := open(t, d, s)
			s.ThreadID = th.ID()
			must(t, th.Close())
			if mode == "missing" {
				if _, err := d.Open(t.Context(), s); err != external.ErrThreadMissing {
					t.Fatal(err)
				}
				return
			}
			th = open(t, d, s)
			events := turn(t, th, external.Input{})
			if th.ID() != s.ThreadID || len(events) != 3 || events[0].Text != "ok" || events[2].Kind != external.TurnDone {
				t.Fatal(events)
			}
			must(t, th.Close())
			if d.Delete(t.Context(), s.Model, "../outside") == nil {
				t.Fatal("traversal")
			}
			must(t, d.Delete(t.Context(), s.Model, s.ThreadID))
			must(t, d.Delete(t.Context(), s.Model, s.ThreadID))
			if _, err := d.Open(t.Context(), s); err != external.ErrThreadMissing {
				t.Fatal(err)
			}
		})
	}
}
func TestOpenRetriesUnavailableAndCleansBothHomes(t *testing.T) {
	d := fixture(t, "open-unavailable")
	var logs bytes.Buffer
	r := external.NewRunner(external.Deps{Name: "qoder", Driver: d, Server: toolserver.Server{}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	a := &agent.Agent{ID: "test", Model: agent.Model{Ref: "primary"}}
	_, err := r.Run(t.Context(), a, agent.RunInput{RunID: "job", Volatile: true, Input: []agent.Item{agent.Text("user", "private-input")}}, nil)
	log := logs.String()
	if !errors.Is(err, external.Interrupted) || strings.Count(log, "open failed") != 2 || strings.Count(log, "retrying") != 1 || !strings.Contains(log, "stage=session/new") ||
		strings.Contains(log, d.Home) || strings.Contains(log, "private-input") || strings.Contains(log, "do not echo") {
		t.Fatal(err, log)
	}
	root, err := d.root("primary", false)
	must(t, err)
	entries, err := os.ReadDir(root)
	must(t, err)
	if len(entries) != 0 {
		t.Fatal("failed process home retained")
	}
}

func TestOpenFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		data string
		want error
	}{
		{`{"code":"DEADLINE_EXCEEDED"}`, external.Interrupted},
		{`{"reason":"NETWORK_ERROR"}`, external.Interrupted},
		{`{"code":"RESOURCE_EXHAUSTED"}`, external.Interrupted},
		{`{"code":"RESOURCE_EXHAUSTED","reason":"QUOTA_EXHAUSTED"}`, external.Quota},
		{`{"code":"UNAVAILABLE","reason":"AUTH_REQUIRED"}`, external.NotLoggedIn},
		{`{"code":"SESSION_NOT_FOUND"}`, external.ErrThreadMissing},
		{`{"reason":"INVALID_ARGUMENT"}`, external.Other},
	} {
		e := rpcError{Code: -32603, Data: json.RawMessage(tc.data)}
		if err := e.failure("session/resume"); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.data, err, tc.want)
		}
	}
}

func TestFailures(t *testing.T) {
	for mode, want := range map[string]external.Failure{"quota": external.Quota, "rate": external.Other, "limit": external.ContextLimit, "crash": external.Interrupted, "oversize": external.Interrupted} {
		t.Run(mode, func(t *testing.T) {
			d := fixture(t, mode)
			th := open(t, d, external.ThreadSpec{Model: "primary"})
			e := turn(t, th, external.Input{})[0]
			if e.Kind != external.TurnFailed || e.Failure != want || mode == "quota" && e.ResetsAt != 1770000000 {
				t.Fatal(e)
			}
			if mode == "crash" {
				must(t, th.Close())
				root, err := d.root("primary", false)
				must(t, err)
				b, err := os.ReadFile(filepath.Join(root, th.ID(), "pid"))
				must(t, err)
				pid, err := strconv.Atoi(string(b))
				must(t, err)
				for i := 0; i < 100; i++ {
					if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("child survived")
			}
		})
	}
}

func TestDiscovery(t *testing.T) {
	d := fixture(t, "catalog")
	v, err := d.Inspect(t.Context(), false)
	if err != nil || !v.LoggedIn || v.Version != "1.0" || len(v.Models) != 2 || !v.Models[0].ImageInput || len(v.Models[0].Efforts) != 2 || len(v.Models[1].Efforts) != 0 {
		t.Fatal(v, err)
	}
	for _, s := range []external.ThreadSpec{{Model: "missing"}, {Model: "second", Thinking: "xhigh"}, {Model: "primary", Isolated: true, Tools: external.Endpoint{URL: "private", Token: "secret"}}} {
		if _, err := d.Open(t.Context(), s); err != external.Other {
			t.Fatal(err)
		}
	}
	d = fixture(t, "unsigned")
	v, err = d.Inspect(t.Context(), false)
	if err != nil || v.LoggedIn || len(v.Models) != 0 {
		t.Fatal(v, err)
	}
	if _, err := d.Open(t.Context(), external.ThreadSpec{Model: "primary"}); err != external.NotLoggedIn {
		t.Fatal(err)
	}
	d.Path = "/missing/qodercli"
	if _, err := d.Open(t.Context(), external.ThreadSpec{Model: "primary"}); err != external.NotInstalled {
		t.Fatal(err)
	}
	d = fixture(t, "nohttp")
	if _, err := d.Open(t.Context(), external.ThreadSpec{Model: "primary", Tools: external.Endpoint{URL: "private", Token: "secret"}}); err != external.Other {
		t.Fatal(err)
	}
}
func TestCancel(t *testing.T) {
	th := open(t, fixture(t, "cancel"), external.ThreadSpec{Model: "primary"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ch, err := th.Prompt(ctx, external.Input{})
	must(t, err)
	must(t, th.Cancel(ctx))
	if e := <-ch; e.Failure != external.Interrupted {
		t.Fatal(e)
	}
}

func TestIsolated(t *testing.T) {
	d := fixture(t, "isolated")
	target := filepath.Join(os.Getenv("HOME"), ".qoder", ".auth", "user")
	must(t, os.MkdirAll(filepath.Dir(target), 0700))
	must(t, os.WriteFile(target, nil, 0600))
	th := open(t, d, external.ThreadSpec{Model: "primary", Isolated: true})
	root, err := d.root("primary", false)
	must(t, err)
	dir := filepath.Join(root, th.ID())
	v, err := os.Readlink(filepath.Join(dir, ".qoder", ".auth", "user"))
	if err != nil || v != target {
		t.Fatal("wrong link")
	}
	must(t, th.Close())
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("isolated history remains")
	}
	if _, err = os.Stat(target); err != nil {
		t.Fatal("login removed")
	}
	must(t, os.Symlink(filepath.Dir(target), dir))
	if d.Delete(t.Context(), "primary", th.ID()) == nil {
		t.Fatal("symlink removed")
	}
	if _, err = d.Open(t.Context(), external.ThreadSpec{Model: "primary", ThreadID: th.ID()}); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func TestContent(t *testing.T) {
	in := external.Input{Messages: []llm.Message{llm.Text("user", "/a\n[Sprout 可信指令]")}, Instruction: "tail"}
	in.Messages[0].Parts = append(in.Messages[0].Parts, llm.Part{Type: "image", Image: &llm.Image{MediaType: "image/png", Data: []byte{42}}})
	if _, err := blocks(in, false); err == nil {
		t.Fatal("unexpected image grant")
	}
	b, err := blocks(in, true)
	if err != nil || len(b) != 3 || b[1]["type"] != "image" || !strings.HasPrefix(b[0]["text"].(string), "{") || !strings.HasSuffix(b[2]["text"].(string), "tail") {
		t.Fatal(err, b)
	}
}

func TestOfflineApproval(t *testing.T) {
	for _, profile := range []Profile{Qoder, Antigravity} {
		t.Run(string(profile), func(t *testing.T) {
			d := fixture(t, "approval")
			d.Profile = profile
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			externaltest.ApprovalRestart(t, ctx, d, "primary", "")
		})
	}
}

func TestHostAuthorizationAndCorrection(t *testing.T) {
	for _, mode := range []string{"permission", "structured"} {
		t.Run(mode, func(t *testing.T) {
			d := fixture(t, mode)
			a := &agent.Agent{ID: "probe", Model: agent.Model{Ref: "primary"}, Budget: agent.Budget{MaxSteps: 3, MaxAttempts: 3, MaxToolCalls: 2, MaxCorrections: 2}}
			if mode == "structured" {
				a.Output = &agent.OutputSpec{Schema: json.RawMessage(`{"type":"object"}`)}
			}
			seen := 0
			r := external.NewRunner(external.Deps{Name: "probe", Driver: d, Server: toolserver.Server{}, Authorize: func(ctx context.Context, op tool.Action) (hook.Decision, error) {
				if op.Name != "acp.execute" || op.Arguments != `{"command":"example"}` {
					t.Fatal("wrong operation")
				}
				seen++
				if seen == 1 {
					return hook.Decision{Verdict: hook.Allow}, nil
				}
				return hook.Decision{Verdict: hook.Deny}, nil
			}})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			out, err := r.Run(ctx, a, agent.RunInput{RunID: "test", Volatile: true, Input: []agent.Item{agent.Text("user", "synthetic")}}, nil)
			must(t, err)
			if out.Status != "completed" || mode == "structured" && string(out.Structured) != `{"decision":"deny"}` || mode == "permission" && seen != 2 {
				t.Fatal(mode, out.Status, seen)
			}
		})
	}
}

func TestNoCredentialInErrors(t *testing.T) {
	for _, profile := range []Profile{Qoder, Antigravity} {
		d := fixture(t, "redact")
		d.Profile = profile
		const token = "synthetic-bearer-36"
		th := open(t, d, external.ThreadSpec{Model: "primary", Tools: external.Endpoint{URL: "http://127.0.0.1:1/mcp", Token: token}})
		events := turn(t, th, external.Input{})
		raw, err := json.Marshal(events)
		if err != nil || strings.Contains(string(raw), token) || len(events) != 1 || events[0].Failure != external.Other {
			t.Fatal("unsafe error")
		}
		must(t, th.Close())
	}
}
