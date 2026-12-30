package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"errors"
	"testing"
)

func TestInputReceiptRuntimeIndependentImpossibleEOF(t *testing.T) {
	for _, eof := range []bool{false, true} {
		t.Run(map[bool]string{false: "false-to-true", true: "true-to-false"}[eof], func(t *testing.T) {
			o := hostport.Owner{SessionID: "synthetic", AgentID: "agent", ActionID: "exec"}
			id := hostport.ProcessID(o)
			hash := fingerprint(struct {
				Data     string
				EOF      bool
				Supplied bool
			}{"x", eof, false})
			p := &process{r: record{Owner: o, Result: execcontract.Result{SessionID: id, Status: "completed"}, Writes: map[string]inputReceipt{"call": {Hash: hash, Done: true, Result: hostport.InputResult{SessionID: id, BytesWritten: 1, StdinClosed: !eof}}}}}
			m := &Manager{processes: map[string]*process{id: p}}
			_, found, e := m.InputReceipt(o, id, "call", "x", eof)
			if !errors.Is(e, execcontract.ErrInvalid) || found {
				t.Fatalf("impossible EOF receipt accepted: eof=%v found=%v err=%v", eof, found, e)
			}
		})
	}
}
