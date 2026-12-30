package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"errors"
	"testing"
)

func TestInputReceiptNeverWrites(t *testing.T) {
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "exec"}
	id := hostport.ProcessID(o)
	p := &process{r: record{Owner: o, Result: execcontract.Result{SessionID: id, Status: "completed"}, Writes: map[string]inputReceipt{}}}
	m := &Manager{processes: map[string]*process{id: p}}
	if _, found, e := m.InputReceipt(o, id, "call", " ", false); e != nil || found {
		t.Fatal(found, e)
	}
	hash := fingerprint(struct {
		Data     string
		EOF      bool
		Supplied bool
	}{" ", false, false})
	p.r.Writes["call"] = inputReceipt{Hash: hash}
	if _, _, e := m.InputReceipt(o, id, "call", " ", false); !errors.Is(e, execcontract.ErrOutcomeUnknown) {
		t.Fatal("pending input fabricated", e)
	}
	p.r.Writes["call"] = inputReceipt{Hash: hash, Done: true, Result: hostport.InputResult{SessionID: id, BytesWritten: 1}}
	got, found, e := m.InputReceipt(o, id, "call", " ", false)
	if e != nil || !found || got.BytesWritten != 1 {
		t.Fatal(got, found, e)
	}
	if _, _, e = m.InputReceipt(o, id, "call", "x", false); !errors.Is(e, execcontract.ErrConflict) {
		t.Fatal("changed literal input", e)
	}
	if _, _, e = m.InputReceipt(hostport.Owner{SessionID: "s", AgentID: "other"}, id, "call", " ", false); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross agent", e)
	}
	for _, bad := range []hostport.InputResult{{SessionID: "foreign", BytesWritten: 1}, {SessionID: id, BytesWritten: -1}, {SessionID: id, BytesWritten: 2}, {SessionID: id, BytesWritten: 1, StdinClosed: true}} {
		p.r.Writes["call"] = inputReceipt{Hash: hash, Done: true, Result: bad}
		if _, _, e = m.InputReceipt(o, id, "call", " ", false); !errors.Is(e, execcontract.ErrInvalid) {
			t.Fatal("corrupt input receipt", bad, e)
		}
	}
}
