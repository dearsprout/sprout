package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

// A synthetic process lets Kill time out deterministically. No subprocess,
// cgroup, namespace or existing runtime is accessed by this test.
func TestIndependentStopIntentPersistsBeforeCancellationAndRestores(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	id := hostport.ProcessID(o)
	p := &process{r: record{Owner: o, OutputVersion: 1, Result: execcontract.Result{SessionID: id, Status: "running"}, Started: time.Now()}, done: make(chan struct{}), changed: make(chan struct{})}
	m := &Manager{root: root, processes: map[string]*process{id: p}}
	cancelled := false
	p.cancel = func() {
		cancelled = true
		b, e := root.ReadFile(id + ".json")
		if e != nil {
			t.Error(e)
			return
		}
		var saved record
		if json.Unmarshal(b, &saved) != nil || !saved.StopRequested || saved.Result.FailureKind != "killed" {
			t.Error("cancel preceded durable stop intent")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, e = m.Kill(ctx, o, id)
	if !errors.Is(e, context.Canceled) || !cancelled {
		t.Fatalf("expected stop timeout %v cancelled=%v", e, cancelled)
	}
	pending := m.PendingStops()
	if len(pending) != 1 || pending[0] != o {
		t.Fatal("lost stop retry")
	}
	restored := &Manager{root: root, processes: map[string]*process{}}
	if e = restored.restore(); e != nil {
		t.Fatal(e)
	}
	r, e := restored.Outcome(o)
	if e != nil || r.Status != "failed" || r.FailureKind != "outcome_unknown" {
		t.Fatal("restart invented result", r, e)
	}
	if len(restored.PendingStops()) != 0 {
		t.Fatal("restored terminal remained running")
	}
	if !restored.processes[id].r.StopRequested {
		t.Fatal("stop marker not retained on disk")
	}
}
