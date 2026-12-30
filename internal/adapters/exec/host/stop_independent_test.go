package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestIndependentStopAwaitConcurrentErrorSnapshot(t *testing.T) {
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	p := &process{r: record{Owner: o, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "running"}, Started: time.Now(), Background: true}}
	m := &Manager{processes: map[string]*process{hostport.ProcessID(o): p}}
	sentinel := errors.New("synthetic persistence failure")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20000; i++ {
			m.mu.Lock()
			if i%2 == 0 {
				p.err = sentinel
			} else {
				p.err = nil
			}
			m.mu.Unlock()
		}
	}()
	for i := 0; i < 20000; i++ {
		_, e := m.Await(context.Background(), o, hostport.ProcessID(o), 0)
		if e != nil && !errors.Is(e, sentinel) {
			t.Fatal(e)
		}
	}
	wg.Wait()
}
