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

func pollFixture(t *testing.T) (*Manager, hostport.Owner, *process) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	o := hostport.Owner{SessionID: "poll-session", AgentID: "poll-agent", ActionID: "exec-call"}
	p := &process{r: record{Owner: o, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "running"}, Started: time.Now(), OutputVersion: 1, StdoutBytes: []byte("first"), Output: []byte("first")}, changed: make(chan struct{}), done: make(chan struct{})}
	return &Manager{root: root, processes: map[string]*process{hostport.ProcessID(o): p}}, o, p
}

func TestPollActionReplayAndRestart(t *testing.T) {
	m, o, p := pollFixture(t)
	id := hostport.ProcessID(o)
	if _, found, err := m.PollReceipt(o, id, "read", 0); err != nil || found || p.r.PollOut != 0 {
		t.Fatal("recovery consumed output", found, err)
	}
	first, err := m.PollAction(t.Context(), o, id, "read", 0)
	if err != nil || first.Stdout != "first" {
		t.Fatal(first, err)
	}
	// New output and terminal delivery cannot rewrite a completed consuming read.
	p.r.StdoutBytes = append(p.r.StdoutBytes, []byte("later")...)
	p.r.Output = append(p.r.Output, []byte("later")...)
	p.r.Result.Status = "completed"
	p.r.Background = true
	replay, err := m.PollAction(t.Context(), o, id, "read", 0)
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatal("reply drift", replay, err)
	}
	if _, err = m.PollAction(t.Context(), o, id, "read", time.Second); !errors.Is(err, execcontract.ErrConflict) {
		t.Fatal("changed request replayed", err)
	}
	if err = m.save(p); err != nil {
		t.Fatal(err)
	}
	reopened := &Manager{root: m.root, processes: map[string]*process{}}
	if err = reopened.restore(); err != nil {
		t.Fatal(err)
	}
	replay, found, err := reopened.PollReceipt(o, id, "read", 0)
	if err != nil || !found || !reflect.DeepEqual(first, replay) {
		t.Fatal("restart lost observation", replay, found, err)
	}
	*replay.OutputTail = "mutated"
	replay, _, err = reopened.PollReceipt(o, id, "read", 0)
	if err != nil || *replay.OutputTail != "first" {
		t.Fatal("receipt aliases caller", err)
	}
	for _, foreign := range []hostport.Owner{{SessionID: "other", AgentID: o.AgentID}, {SessionID: o.SessionID, AgentID: "other"}} {
		if _, _, err = reopened.PollReceipt(foreign, id, "read", 0); !errors.Is(err, execcontract.ErrNotFound) {
			t.Fatal("scope leak", err)
		}
	}
	if err = reopened.Clear(o, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err = reopened.PollReceipt(o, id, "read", 0); !errors.Is(err, execcontract.ErrNotFound) {
		t.Fatal("cleared receipt visible", err)
	}
	clearPayload(&reopened.processes[id].r)
	if len(reopened.processes[id].r.Polls) != 0 {
		t.Fatal("receipt retained private output")
	}
}

func TestPollActionConcurrentRetriesConsumeOnce(t *testing.T) {
	m, o, p := pollFixture(t)
	id := hostport.ProcessID(o)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := m.PollAction(t.Context(), o, id, "same", 0)
			if e != nil || r.Stdout != "first" {
				t.Errorf("retry %q %v", r.Stdout, e)
			}
		}()
	}
	wg.Wait()
	if p.r.PollOut != 5 || len(p.r.Polls) != 1 {
		t.Fatal("multiple cursor advances")
	}
	p.r.StdoutBytes = append(p.r.StdoutBytes, []byte("next")...)
	r, e := m.PollAction(t.Context(), o, id, "next", 0)
	if e != nil || r.Stdout != "next" {
		t.Fatal(r, e)
	}
}

func TestPollActionFailureDoesNotConsume(t *testing.T) {
	for _, mode := range []string{"cancel", "save", "count", "bytes"} {
		t.Run(mode, func(t *testing.T) {
			m, o, p := pollFixture(t)
			ctx := t.Context()
			switch mode {
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "save":
				if err := m.root.Mkdir(hostport.ProcessID(o)+".json", 0700); err != nil {
					t.Fatal(err)
				}
			case "count":
				p.r.Polls = map[string]pollReceipt{}
				for i := range 256 {
					p.r.Polls[strconv.Itoa(i)] = pollReceipt{}
				}
			case "bytes":
				raw, _ := json.Marshal(execcontract.Result{Stdout: strings.Repeat("x", 2<<20)})
				p.r.Polls = map[string]pollReceipt{"large": {Reply: raw}}
			}
			before := len(p.r.Polls)
			if _, e := m.PollAction(ctx, o, hostport.ProcessID(o), "new", 0); e == nil {
				t.Fatal("failure accepted")
			}
			if p.r.PollOut != 0 || p.r.PollErr != 0 || len(p.r.Polls) != before {
				t.Fatal("failed read consumed output or saved receipt")
			}
		})
	}
}

func TestPollActionTimeoutReplay(t *testing.T) {
	m, o, p := pollFixture(t)
	p.r.StdoutBytes = nil
	p.r.Output = nil
	first, e := m.PollAction(t.Context(), o, hostport.ProcessID(o), "timeout", time.Millisecond)
	if e != nil || first.Stdout != "" {
		t.Fatal(first, e)
	}
	p.r.StdoutBytes = []byte("after timeout")
	again, e := m.PollAction(t.Context(), o, hostport.ProcessID(o), "timeout", time.Millisecond)
	if e != nil || !reflect.DeepEqual(first, again) || p.r.PollOut != 0 {
		t.Fatal("timeout retry consumed late output", again, e)
	}
}
