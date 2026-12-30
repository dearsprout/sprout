//go:build linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func controlIndependentFixture(t *testing.T) (*Manager, hostport.Owner, *process) {
	t.Helper()
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	o := hostport.Owner{SessionID: "control-session", AgentID: "control-agent", ActionID: "exec-action"}
	p := &process{r: record{Owner: o, Started: time.Now(), OutputVersion: 1, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "running"}, StdoutBytes: []byte("out秘密"), StderrBytes: []byte("err"), Output: []byte("out秘密err")}, changed: make(chan struct{}), done: make(chan struct{})}
	return &Manager{root: root, processes: map[string]*process{hostport.ProcessID(o): p}}, o, p
}

type controlIndependentCtx struct {
	context.Context
	seen chan struct{}
	once sync.Once
}

func (c *controlIndependentCtx) Err() error {
	e := c.Context.Err()
	c.once.Do(func() { close(c.seen) })
	return e
}

func TestControlIndependentCancellationWhileLocked(t *testing.T) {
	m, o, p := controlIndependentFixture(t)
	base, cancel := context.WithCancel(t.Context())
	ctx := &controlIndependentCtx{Context: base, seen: make(chan struct{})}
	m.mu.Lock()
	done := make(chan error, 1)
	go func() { _, e := m.PollAction(ctx, o, hostport.ProcessID(o), "cancelled", 0); done <- e }()
	<-ctx.seen
	cancel()
	m.mu.Unlock()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatalf("cancellation before state lock consumed output: %v", e)
	}
	if p.r.PollOut != 0 || p.r.PollErr != 0 || len(p.r.Polls) != 0 {
		t.Fatal("cancelled action consumed or persisted")
	}
}

func TestControlIndependentReceiptCorruption(t *testing.T) {
	for _, mode := range []string{"foreign-id", "invalid-status", "null", "unknown-field", "missing-field"} {
		t.Run(mode, func(t *testing.T) {
			m, o, p := controlIndependentFixture(t)
			id := hostport.ProcessID(o)
			if _, e := m.PollAction(t.Context(), o, id, "read", 0); e != nil {
				t.Fatal(e)
			}
			receipt := p.r.Polls["read"]
			var row map[string]any
			if e := json.Unmarshal(receipt.Reply, &row); e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "foreign-id":
				row["sessionId"] = "foreign-process"
			case "invalid-status":
				row["status"] = "invented"
			case "null":
				row = nil
			case "unknown-field":
				row["foreignPayload"] = "secret"
			case "missing-field":
				delete(row, "sessionId")
			}
			receipt.Reply, _ = json.Marshal(row)
			p.r.Polls["read"] = receipt
			p.r.Result.Status = "completed"
			if e := m.save(p); e != nil {
				t.Fatal(e)
			}
			reopened := &Manager{root: m.root, processes: map[string]*process{}}
			if e := reopened.restore(); e != nil {
				return
			}
			if r, found, e := reopened.PollReceipt(o, id, "read", 0); e == nil || found {
				t.Fatalf("corrupt persisted observation accepted: %+v %v %v", r, found, e)
			}
		})
	}
}

func TestControlIndependentReplayConcurrencyAndRestore(t *testing.T) {
	m, o, p := controlIndependentFixture(t)
	id := hostport.ProcessID(o)
	var wg sync.WaitGroup
	got := make([]execcontract.Result, 24)
	fail := make([]error, 24)
	for i := range got {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], fail[i] = m.PollAction(t.Context(), o, id, "runtime-call-1", 0) }()
	}
	wg.Wait()
	for i := range got {
		if fail[i] != nil || !reflect.DeepEqual(got[i], got[0]) {
			t.Fatalf("retries differ: %d %v", i, fail[i])
		}
	}
	if got[0].Stdout != "out秘密" || got[0].Stderr != "err" || len(p.r.Polls) != 1 {
		t.Fatal("first output lost")
	}
	p.r.StdoutBytes = append(p.r.StdoutBytes, []byte("next")...)
	p.r.Output = append(p.r.Output, []byte("next")...)
	p.r.Result.Status = "completed"
	p.r.Background = true
	if e := m.save(p); e != nil {
		t.Fatal(e)
	}
	reopened := &Manager{root: m.root, processes: map[string]*process{}}
	if e := reopened.restore(); e != nil {
		t.Fatal(e)
	}
	r, e := reopened.PollAction(t.Context(), o, id, "runtime-call-1", 0)
	if e != nil || !reflect.DeepEqual(r, got[0]) {
		t.Fatal("reopen/terminal changed receipt", e)
	}
	if _, e = reopened.PollAction(t.Context(), o, id, "new-call", 0); !errors.Is(e, execcontract.ErrCompletionQueued) {
		t.Fatal("undelivered terminal drained", e)
	}
	if _, e = reopened.PollAction(t.Context(), o, id, "runtime-call-1", time.Second); !errors.Is(e, execcontract.ErrConflict) {
		t.Fatal("different timeout accepted", e)
	}
	*r.OutputTail = "caller-mutated"
	r, found, e := reopened.PollReceipt(o, id, "runtime-call-1", 0)
	if e != nil || !found || *r.OutputTail != "out秘密err" {
		t.Fatal("replay pointer aliased")
	}
	for _, foreign := range []hostport.Owner{{SessionID: "other", AgentID: o.AgentID, ActionID: "x"}, {SessionID: o.SessionID, AgentID: "other", ActionID: "x"}} {
		if _, _, e = reopened.PollReceipt(foreign, id, "runtime-call-1", 0); !errors.Is(e, execcontract.ErrNotFound) {
			t.Fatal("cross-owner replay", e)
		}
	}
	if e = reopened.Clear(o, id); e != nil {
		t.Fatal(e)
	}
	if _, _, e = reopened.PollReceipt(o, id, "runtime-call-1", 0); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cleared reply visible")
	}
	if e = reopened.Ack(o, id); e != nil {
		t.Fatal(e)
	}
	b, e := reopened.root.ReadFile(id + ".json")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(b), "秘密") || strings.Contains(string(b), "runtime-call-1") || strings.Contains(string(b), "bmV4dA==") {
		t.Fatal("clear+ack retained plaintext", string(b))
	}
}

func TestControlIndependentTimeoutAndCancelAwait(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancelled), func(t *testing.T) {
			m, o, p := controlIndependentFixture(t)
			p.r.StdoutBytes = nil
			p.r.StderrBytes = nil
			p.r.Output = nil
			id := hostport.ProcessID(o)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if cancelled {
				time.AfterFunc(10*time.Millisecond, cancel)
			}
			timeout := 20 * time.Millisecond
			if cancelled {
				timeout = time.Second
			}
			first, e := m.PollAction(ctx, o, id, "wait", timeout)
			if cancelled {
				if !errors.Is(e, context.Canceled) || len(p.r.Polls) != 0 {
					t.Fatal("cancelled wait persisted", e)
				}
				return
			}
			if e != nil || first.Stdout != "" || first.Stderr != "" {
				t.Fatal(first, e)
			}
			p.r.StdoutBytes = []byte("late")
			p.r.Output = []byte("late")
			r, e := m.PollAction(t.Context(), o, id, "wait", timeout)
			if e != nil || !reflect.DeepEqual(first, r) || p.r.PollOut != 0 {
				t.Fatal("timeout retry consumed late output", e)
			}
			r, e = m.PollAction(t.Context(), o, id, "next", 0)
			if e != nil || r.Stdout != "late" {
				t.Fatal("late output lost", e)
			}
		})
	}
}

func TestControlIndependentSaveFailureAndLimits(t *testing.T) {
	for _, mode := range []string{"save", "count", "bytes"} {
		t.Run(mode, func(t *testing.T) {
			m, o, p := controlIndependentFixture(t)
			id := hostport.ProcessID(o)
			switch mode {
			case "save":
				if e := m.root.Mkdir(id+".json", 0700); e != nil {
					t.Fatal(e)
				}
			case "count":
				for i := range 256 {
					if _, e := m.PollAction(t.Context(), o, id, strconv.Itoa(i), 0); e != nil {
						t.Fatal(i, e)
					}
				}
				p.r.StdoutBytes = append(p.r.StdoutBytes, []byte("pending")...)
			case "bytes":
				raw, _ := json.Marshal(execcontract.Result{SessionID: id, Status: "running", Stdout: strings.Repeat("x", (2<<20)-100)})
				p.r.Polls = map[string]pollReceipt{"large": {Request: fingerprint(time.Duration(0)), Reply: raw}}
			}
			beforeOut, beforeErr, beforeCount := p.r.PollOut, p.r.PollErr, len(p.r.Polls)
			if _, e := m.PollAction(t.Context(), o, id, "new", 0); e == nil {
				t.Fatal("failure/limit ignored")
			}
			if p.r.PollOut != beforeOut || p.r.PollErr != beforeErr || len(p.r.Polls) != beforeCount {
				t.Fatal("failed read mutated consumption")
			}
			if mode == "count" {
				r, e := m.PollAction(t.Context(), o, id, "0", 0)
				if e != nil || r.Stdout != "out秘密" {
					t.Fatal("at-capacity replay denied", e)
				}
			}
			if mode == "save" {
				if e := m.root.Remove(id + ".json"); e != nil {
					t.Fatal(e)
				}
				r, e := m.PollAction(t.Context(), o, id, "new", 0)
				if e != nil || r.Stdout != "out秘密" || r.Stderr != "err" {
					t.Fatal("failed save lost unread output", e)
				}
			}
		})
	}
}

func TestControlIndependentRestoreReceiptLimits(t *testing.T) {
	for _, mode := range []string{"action", "hash", "count", "bytes"} {
		t.Run(mode, func(t *testing.T) {
			m, o, p := controlIndependentFixture(t)
			id := hostport.ProcessID(o)
			if _, e := m.PollAction(t.Context(), o, id, "read", 0); e != nil {
				t.Fatal(e)
			}
			r := p.r.Polls["read"]
			switch mode {
			case "action":
				p.r.Polls = map[string]pollReceipt{"": r}
			case "hash":
				r.Request = strings.Repeat("z", 64)
				p.r.Polls["read"] = r
			case "count":
				for i := range 257 {
					p.r.Polls[strconv.Itoa(i)] = r
				}
			case "bytes":
				var value execcontract.Result
				if e := json.Unmarshal(r.Reply, &value); e != nil {
					t.Fatal(e)
				}
				value.Stdout = strings.Repeat("x", 2<<20)
				r.Reply, _ = json.Marshal(value)
				p.r.Polls["read"] = r
			}
			p.r.Result.Status = "completed"
			if e := m.save(p); e != nil {
				t.Fatal(e)
			}
			reopened := &Manager{root: m.root, processes: map[string]*process{}}
			if e := reopened.restore(); e == nil {
				t.Fatal("corrupted capacity/identity loaded")
			}
		})
	}
}

func TestControlIndependentPublishedStateQuarantine(t *testing.T) {
	// Synthetic post-publication state exercises the read fence and reopen path;
	// it does not inject a real filesystem directory-fsync failure.
	m, o, p := controlIndependentFixture(t)
	id := hostport.ProcessID(o)
	first, e := m.PollAction(t.Context(), o, id, "published", 0)
	if e != nil {
		t.Fatal(e)
	}
	marker := errors.New("synthetic directory-sync failure after rename")
	p.err = &publishedStateError{marker}
	out, errCursor := p.r.PollOut, p.r.PollErr
	if _, e = m.PollAction(t.Context(), o, id, "new", 0); !errors.Is(e, marker) {
		t.Fatal("uncertain publication allowed another consuming read", e)
	}
	if _, _, e = m.PollReceipt(o, id, "published", 0); !errors.Is(e, marker) {
		t.Fatal("uncertain receipt reported success", e)
	}
	p.r.StdoutBytes = append(p.r.StdoutBytes, []byte("later")...)
	p.r.Result.Status = "completed"
	if e = m.save(p); e != nil {
		t.Fatal(e)
	}
	if p.r.PollOut != out || p.r.PollErr != errCursor || len(p.r.Polls) != 1 {
		t.Fatal("later state overwrote published receipt")
	}
	reopened := &Manager{root: m.root, processes: map[string]*process{}}
	if e = reopened.restore(); e != nil {
		t.Fatal(e)
	}
	r, found, e := reopened.PollReceipt(o, id, "published", 0)
	if e != nil || !found || !reflect.DeepEqual(r, first) {
		t.Fatal("reopen lost published observation", e)
	}
}
