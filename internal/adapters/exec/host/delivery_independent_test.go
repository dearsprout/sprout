//go:build linux

package host

import (
	"context"
	"errors"
	"os"
	"testing"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

type independentReceiver func(context.Context, hostport.Completion) error

func (f independentReceiver) ReceiveProcessCompletion(c context.Context, r hostport.Completion) error {
	return f(c, r)
}

// Synthetic durable records exercise actual save/restore/Clear/Deliver/Ack on
// Linux. This deliberately does not claim new shell execution coverage.
func TestIndependentDeliveryDurableWindows(t *testing.T) {
	for _, mode := range []string{"foreground", "background-cleared", "running-recovery"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			owner := hostport.Owner{SessionID: "independent-session", AgentID: "independent-child", ActionID: "call-round-9"}
			id := hostport.ProcessID(owner)
			p := &process{r: record{Owner: owner, OutputVersion: 1, Result: execcontract.Result{SessionID: id, Status: "completed"}, StdoutBytes: []byte("private\x00中文"), StderrBytes: []byte("stderr"), Background: mode == "background-cleared"}}
			if mode == "running-recovery" {
				p.r.Result.Status = "running"
			}
			m := &Manager{root: root, processes: map[string]*process{id: p}}
			if err = m.save(p); err != nil {
				t.Fatal(err)
			}
			if mode == "background-cleared" {
				if err = m.Clear(owner, id); err != nil {
					t.Fatal(err)
				}
				if _, err = m.Log(owner, id, 0, 10); !errors.Is(err, execcontract.ErrNotFound) {
					t.Fatal("cleared still visible", err)
				}
			}
			m = &Manager{root: root, processes: map[string]*process{}}
			if err = m.restore(); err != nil {
				t.Fatal(err)
			}
			attempts := 0
			receiver := independentReceiver(func(_ context.Context, c hostport.Completion) error {
				attempts++
				if c.Owner != owner || c.Result.Stdout != "private\x00中文" {
					t.Fatalf("lost private payload %+v", c)
				}
				if mode == "running-recovery" && c.Result.FailureKind != "outcome_unknown" {
					t.Fatal("recovery guessed outcome")
				}
				if attempts == 1 {
					return errors.New("DB refused commit")
				}
				return nil
			})
			if err = m.Deliver(t.Context(), receiver); err == nil {
				t.Fatal("failed commit acked")
			}
			m = &Manager{root: root, processes: map[string]*process{}}
			if err = m.restore(); err != nil {
				t.Fatal(err)
			}
			if err = m.Deliver(t.Context(), receiver); err != nil {
				t.Fatal(err)
			}
			m = &Manager{root: root, processes: map[string]*process{}}
			if err = m.restore(); err != nil {
				t.Fatal(err)
			}
			if err = m.Deliver(t.Context(), receiver); err != nil {
				t.Fatal(err)
			}
			if attempts != 2 {
				t.Fatal("duplicate after Ack", attempts)
			}
			if mode == "background-cleared" && len(m.processes[id].r.StdoutBytes) != 0 {
				t.Fatal("ack did not reclaim hidden output")
			}
		})
	}
}

func TestIndependentDeliveryDoesNotBlockOtherOwners(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m := &Manager{root: root, processes: map[string]*process{}}
	for _, agent := range []string{"child-a", "child-b"} {
		o := hostport.Owner{SessionID: "s", AgentID: agent, ActionID: "x"}
		id := hostport.ProcessID(o)
		m.processes[id] = &process{r: record{Owner: o, Result: execcontract.Result{SessionID: id, Status: "completed"}}}
	}
	count := map[string]int{}
	err = m.Deliver(t.Context(), independentReceiver(func(_ context.Context, c hostport.Completion) error {
		count[c.Owner.AgentID]++
		if c.Owner.AgentID == "child-a" {
			return errors.New("unavailable recipient")
		}
		return nil
	}))
	if err == nil || count["child-a"] != 1 || count["child-b"] != 1 {
		t.Fatal("head of line blocking", count, err)
	}
}
