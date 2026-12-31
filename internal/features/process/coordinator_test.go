package process

import (
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

	"context"
	"errors"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"sync"
	"testing"
	"time"
)

type fixtureStore struct {
	mu                sync.Mutex
	owner             hostport.Owner
	inline, delivered int
}

func (s *fixtureStore) PendingProcesses(context.Context) ([]hostport.Owner, error) { return nil, nil }
func (s *fixtureStore) RegisterProcess(context.Context, workdata.Work, rttool.Call) (hostport.Owner, error) {
	return s.owner, nil
}
func (s *fixtureStore) CommitProcessReply(_ context.Context, c hostport.Completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Result.Status != "running" {
		s.inline++
	}
	return nil
}
func (s *fixtureStore) ReceiveProcessCompletion(context.Context, hostport.Completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delivered++
	return nil
}

type fixtureHost struct {
	mu          sync.Mutex
	result      hostport.Completion
	exists, ack bool
	during      func()
	started     int
}

func (h *fixtureHost) Start(context.Context, hostport.Owner, hostport.Request) (execcontract.Result, error) {
	h.mu.Lock()
	h.exists = true
	h.started++
	h.mu.Unlock()
	if h.during != nil {
		h.during()
	}
	return h.result.Result, nil
}
func (h *fixtureHost) Outcome(hostport.Owner) (execcontract.Result, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.exists {
		return execcontract.Result{}, execcontract.ErrNotFound
	}
	return h.result.Result, nil
}
func (h *fixtureHost) Ack(hostport.Owner, string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ack = true
	return nil
}
func (h *fixtureHost) Deliver(ctx context.Context, r hostport.Receiver) error {
	h.mu.Lock()
	send := h.exists && !h.ack
	h.mu.Unlock()
	if !send {
		return nil
	}
	if err := r.ReceiveProcessCompletion(ctx, h.result); err != nil {
		return err
	}
	return h.Ack(h.result.Owner, h.result.Result.SessionID)
}

func TestForegroundNotificationCannotOvertakeInlineReceipt(t *testing.T) {
	owner := hostport.Owner{SessionID: "session", AgentID: "agent", ActionID: "action"}
	host := &fixtureHost{result: hostport.Completion{Owner: owner, Result: execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "completed", Stdout: "output"}}}
	store := &fixtureStore{owner: owner}
	c, err := Open(t.Context(), host, store)
	if err != nil {
		t.Fatal(err)
	}
	host.during = func() {
		if err := host.Deliver(t.Context(), c); !errors.Is(err, execcontract.ErrBusy) {
			t.Fatalf("terminal notification overtook active invocation: %v", err)
		}
	}
	if _, err := c.Exec(t.Context(), workdata.Work{}, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"fixture","purpose":"检查文件"}`}}); err != nil {
		t.Fatal(err)
	}
	if err := host.Deliver(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if store.inline != 1 || store.delivered != 0 || host.started != 1 || !host.ack {
		t.Fatal("foreground delivered twice")
	}
}

func TestDeliveryWorkerStopsWithItsOwner(t *testing.T) {
	owner := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	host := &fixtureHost{result: hostport.Completion{Owner: owner, Result: execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "completed"}}}
	store := &fixtureStore{owner: owner}
	c, err := Open(t.Context(), host, store)
	if err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	host.exists = true
	host.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.RunDelivery(ctx) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		received := store.delivered
		store.mu.Unlock()
		if received == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("delivery worker leaked")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.delivered != 1 {
		t.Fatal("background result not delivered")
	}
}

func (h *fixtureHost) Await(_ context.Context, owner hostport.Owner, _ string, _ int) (execcontract.Result, error) {
	return h.Outcome(owner)
}
func (h *fixtureHost) Kill(_ context.Context, owner hostport.Owner, _ string) (execcontract.Result, error) {
	return h.Outcome(owner)
}

func (s *fixtureStore) StartProcess(ctx context.Context, _ workdata.Work, _ hostport.Owner, _ rttool.Call, start func(context.Context) error) error {
	return start(ctx)
}
func (s *fixtureStore) ProcessStops(context.Context) ([]processdata.Stop, error) { return nil, nil }
func (s *fixtureStore) ConfirmProcessStop(context.Context, hostport.Owner) error { return nil }

func (h *fixtureHost) PendingStops() []hostport.Owner { return nil }

func (s *fixtureStore) ProcessToolReply(context.Context, workdata.Work, rttool.Call) (string, bool, error) {
	return "", false, nil
}
