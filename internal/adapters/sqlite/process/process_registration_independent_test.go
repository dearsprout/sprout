package process_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// Controlled host, real coordinator/Registry/SQLite. No OS execution.
type registrationIndependentHost struct {
	*controlHost
	fault      error
	malformed  bool
	dispatched int
}

func (h *registrationIndependentHost) Write(ctx context.Context, o hostport.Owner, id, action, data string, eof bool) (hostport.InputResult, error) {
	h.dispatched++
	if h.fault != nil {
		return hostport.InputResult{}, h.fault
	}
	r, e := h.controlHost.Write(ctx, o, id, action, data, eof)
	if h.malformed {
		r.SessionID = ""
	}
	return r, e
}

func (h *registrationIndependentHost) SendKeys(ctx context.Context, o hostport.Owner, id, action string, keys []string, eof bool) (hostport.InputResult, error) {
	b, e := hostport.EncodeKeys(keys)
	if e != nil {
		return hostport.InputResult{}, e
	}
	return h.Write(ctx, o, id, action, string(b), eof)
}

func (h *registrationIndependentHost) PollAction(ctx context.Context, o hostport.Owner, id, action string, d time.Duration) (execcontract.Result, error) {
	h.dispatched++
	if h.fault != nil {
		return execcontract.Result{}, h.fault
	}
	r, e := h.controlHost.PollAction(ctx, o, id, action, d)
	if h.malformed {
		r.OutputChars = nil
	}
	return r, e
}

func (h *registrationIndependentHost) Kill(ctx context.Context, o hostport.Owner, id string) (execcontract.Result, error) {
	h.dispatched++
	if h.fault != nil {
		return execcontract.Result{}, h.fault
	}
	r, e := h.controlHost.Kill(ctx, o, id)
	if h.malformed {
		r.SessionID = ""
	}
	return r, e
}

func (h *registrationIndependentHost) Clear(o hostport.Owner, id string) error {
	h.dispatched++
	if h.fault != nil {
		return h.fault
	}
	return h.controlHost.Clear(o, id)
}

func registrationIndependentCheckpoint(t *testing.T, s *sqlite.Store, w workdata.Work, call rttool.Call) rttool.Call {
	t.Helper()
	raw, _ := json.Marshal(processCheckpoint(call))
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, raw))
	return call
}

func registrationIndependentRegistry(s *sqlite.Store, c *processrun.Coordinator) *toolspkg.Registry {
	return toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithProcessControls(c))
}

func TestRegistrationIndependentCanonicalNamesAndFullCallBinding(t *testing.T) {
	for _, name := range []string{"process.list", "process.read_log", "process.poll", "process.write", "process.send_keys", "process.kill", "process.clear"} {
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call := controlFixture(t, s, name)
			h := newControlHost()
			h.seed(o, "running")
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			r := registrationIndependentRegistry(s, c)
			got := sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
			if got.Outcome != toolresult.ToolCompleted {
				t.Fatal(got)
			}
			var hash []byte
			var raw string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT unhex(call_sha256),reply_json FROM process_controls WHERE work_id=?1", w.ID).Scan(&hash, &raw))
			if !bytes.Equal(hash, processdata.CallDigest(call)) || raw != got.Content {
				t.Fatal("original call/reply changed")
			}
			for _, mode := range []string{"old_spelling", "args", "round", "id"} {
				changed := call
				switch mode {
				case "old_spelling":
					changed.Name = strings.ReplaceAll(name, ".", "_")
				case "args":
					changed.Arguments += " "
				case "round":
					changed.Step++
				case "id":
					changed.ID += "-other"
				}
				if _, _, e := s.ProcessControlReply(ctx, w, changed); e == nil {
					t.Fatalf("accepted changed %s", mode)
				}
			}
			recovered, found, e := r.RecoverInterruptedEffect(ctx, w, call)
			sqltest.Require(t, e)
			if !found || recovered != raw {
				t.Fatal("canonical recovery lost exact result")
			}
			again := sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
			if again.Content != raw || again.Outcome != toolresult.ToolCompleted {
				t.Fatal(again)
			}
			total := h.kills
			for _, n := range h.counts {
				total += n
			}
			if total != 1 {
				t.Fatal("duplicate dispatch", total)
			}
		})
	}
}

func TestRegistrationIndependentCommitFailureIsUnknown(t *testing.T) {
	for _, name := range []string{"process.poll", "process.write", "process.send_keys", "process.kill", "process.clear"} {
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call := controlFixture(t, s, name)
			call = registrationIndependentCheckpoint(t, s, w, call)
			h := newControlHost()
			h.seed(o, "running")
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			r := registrationIndependentRegistry(s, c)
			_, e = s.Pool.ExecContext(ctx, `CREATE TABLE reject_registration_independent_parent(id INTEGER PRIMARY KEY); CREATE TABLE reject_registration_independent_violation(id INTEGER REFERENCES reject_registration_independent_parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER reject_registration_independent AFTER UPDATE ON process_controls WHEN NEW.reply_json IS NOT NULL BEGIN INSERT INTO reject_registration_independent_violation VALUES(1); END`)
			sqltest.Require(t, e)
			got := sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
			if got.Outcome != toolresult.ToolUnknown || !strings.Contains(got.Content, "unknown") || strings.Contains(got.Content, "/secret") {
				t.Fatal(got)
			}
			var pending bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT reply_json IS NULL AND completed_at IS NULL FROM process_controls WHERE work_id=?1", w.ID).Scan(&pending))
			if !pending {
				t.Fatal("partial receipt commit")
			}
			_, e = s.Pool.ExecContext(ctx, `DROP TRIGGER reject_registration_independent`)
			sqltest.Require(t, e)
			again := sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
			want := toolresult.ToolCompleted
			if name == "process.kill" || name == "process.clear" {
				want = toolresult.ToolUnknown
			}
			if again.Outcome != want {
				t.Fatal(again)
			}
			total := h.kills
			for _, n := range h.counts {
				total += n
			}
			if total != 1 {
				t.Fatal("side effect repeated", total)
			}
		})
	}
}

func TestRegistrationIndependentProjectionFailureIsUnknown(t *testing.T) {
	for _, name := range []string{"process.poll", "process.write", "process.send_keys", "process.kill"} {
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call := controlFixture(t, s, name)
			call = registrationIndependentCheckpoint(t, s, w, call)
			h := &registrationIndependentHost{controlHost: newControlHost(), malformed: true}
			h.seed(o, "running")
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			got := sqltest.InvokeAuthorized(registrationIndependentRegistry(s, c), ctx, w, call, permissions.Action{})
			if got.Outcome != toolresult.ToolUnknown || h.dispatched != 1 {
				t.Fatal(got, h.dispatched)
			}
		})
	}
}

func TestRegistrationIndependentHostErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fault   error
		unknown bool
	}{{"invalid", execcontract.ErrInvalid, false}, {"closed", execcontract.ErrInputClosed, false}, {"unavailable", execcontract.ErrUnavailable, false}, {"queued", execcontract.ErrCompletionQueued, false}, {"timeout", context.DeadlineExceeded, true}, {"cancel", context.Canceled, true}, {"io", errors.New("io /secret"), true}, {"joined", errors.Join(execcontract.ErrOutcomeUnknown, execcontract.ErrInvalid), true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call := controlFixture(t, s, "process.write")
			call = registrationIndependentCheckpoint(t, s, w, call)
			h := &registrationIndependentHost{controlHost: newControlHost(), fault: tc.fault}
			h.seed(o, "running")
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			got := sqltest.InvokeAuthorized(registrationIndependentRegistry(s, c), ctx, w, call, permissions.Action{})
			if (got.Outcome == toolresult.ToolUnknown) != tc.unknown || got.Outcome == toolresult.ToolCompleted || strings.Contains(got.Content, "/secret") {
				t.Fatal(got)
			}
		})
	}
}
