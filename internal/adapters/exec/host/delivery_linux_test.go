package host

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

type receiverFunc func(context.Context, hostport.Completion) error

func (f receiverFunc) ReceiveProcessCompletion(ctx context.Context, c hostport.Completion) error {
	return f(ctx, c)
}

func receiptManager(t *testing.T, owner hostport.Owner, background bool) *Manager {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	m := &Manager{root: root, processes: map[string]*process{}}
	p := &process{r: record{Owner: owner, OutputVersion: 1, Result: execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "completed"}, Started: time.Now(), Output: []byte("receipt"), StdoutBytes: []byte("receipt"), Background: background}, done: make(chan struct{}), changed: make(chan struct{})}
	close(p.done)
	m.processes[hostport.ProcessID(owner)] = p
	if err := m.save(p); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDeliveryPreservesClearedReceiptUntilDurableAck(t *testing.T) {
	for _, background := range []bool{false, true} {
		t.Run(map[bool]string{false: "foreground", true: "background"}[background], func(t *testing.T) {
			owner := hostport.Owner{SessionID: "conversation", AgentID: "agent", ActionID: "action"}
			m := receiptManager(t, owner, background)
			if err := m.Clear(owner, hostport.ProcessID(owner)); err != nil {
				t.Fatal(err)
			}
			if len(m.List(owner)) != 0 {
				t.Fatal("cleared history visible")
			}
			if _, err := m.Log(owner, hostport.ProcessID(owner), 0, 200); !errors.Is(err, execcontract.ErrNotFound) {
				t.Fatal("cleared log visible")
			}
			calls := 0
			offline := errors.New("receiver unavailable")
			receive := receiverFunc(func(_ context.Context, c hostport.Completion) error {
				calls++
				if c.Owner != owner || c.Result.Stdout != "receipt" {
					t.Fatal("receipt lost")
				}
				if calls == 1 {
					return offline
				}
				return nil
			})
			if err := m.Deliver(t.Context(), receive); !errors.Is(err, offline) {
				t.Fatal("missing receiver failure")
			}
			// Reopen private state without launching anything: it must retain hidden
			// payload until the receiver's committed acknowledgement.
			cold := &Manager{root: m.root, processes: map[string]*process{}}
			if err := cold.restore(); err != nil {
				t.Fatal(err)
			}
			if err := cold.Deliver(t.Context(), receive); err != nil {
				t.Fatal(err)
			}
			if err := cold.Deliver(t.Context(), receive); err != nil {
				t.Fatal(err)
			}
			if calls != 2 {
				t.Fatalf("ack replayed %d", calls)
			}
			p := cold.processes[hostport.ProcessID(owner)]
			if !p.r.Cleared || !p.r.Acknowledged || len(p.r.StdoutBytes) != 0 {
				t.Fatal("private clear not finalized")
			}
		})
	}
}
