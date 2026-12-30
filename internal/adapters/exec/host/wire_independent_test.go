package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWireIndependentCurrentRecordObservations(t *testing.T) {
	const frozen = `{"sessionId":"old","status":"completed","cwd":"/home/sprout","stdout":"hi","stderr":"","exitCode":0,"exitSignal":"","failureKind":"","durationMs":17,"truncated":false}`
	var r execcontract.Result
	if e := json.Unmarshal([]byte(frozen), &r); e != nil {
		t.Fatal(e)
	}
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	zero := 0
	no := false
	p := &process{r: record{Owner: o, Result: r, StdoutBytes: []byte("hi"), Output: []byte("hi"), CoreDumped: &no, SignalNumber: &zero}}
	m := &Manager{processes: map[string]*process{hostport.ProcessID(o): p}}
	p.r.OutputVersion = 1
	result := m.result(p)
	if result.OutputTail == nil || *result.OutputTail != "hi" || result.OutputChars == nil || *result.OutputChars != 2 || result.CoreDumped == nil {
		t.Fatal("new observation absent")
	}
	*result.OutputTail = "mutated"
	*result.OutputChars = 99
	*result.CoreDumped = true
	*result.SignalNumber = 99
	again := m.result(p)
	if *again.OutputTail != "hi" || *again.OutputChars != 2 || *again.CoreDumped || *again.SignalNumber != 0 {
		t.Fatal("new observation aliased")
	}
	p.r.CoreDumped = nil
	p.r.SignalNumber = nil
	raw, _ := json.Marshal(m.Snapshots(o))
	if !strings.Contains(string(raw), `"coreDumped":null`) {
		t.Fatal("unknown observation invented", string(raw))
	}
}
