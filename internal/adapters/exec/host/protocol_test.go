package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncodeKeys(t *testing.T) {
	b, e := hostport.EncodeKeys([]string{"C-C", "escape", "ENTER", "f12", "up", "backspace"})
	if e != nil || !bytes.Equal(b, []byte("\x03\x1b\r\x1b[24~\x1b[A\x7f")) {
		t.Fatalf("%q %v", b, e)
	}
	for _, keys := range [][]string{nil, {"enter", "unsupported"}, {"c-"}, {"c-世界"}} {
		b, e := hostport.EncodeKeys(keys)
		if !errors.Is(e, execcontract.ErrInvalid) || b != nil {
			t.Fatalf("partial key output: %q %v", b, e)
		}
	}
}

func TestRequestValidation(t *testing.T) {
	o := hostport.Owner{SessionID: "session", AgentID: "agent", ActionID: "action"}
	empty := ""
	req := hostport.Request{Command: "cat", Stdin: &empty}
	if e := validate(o, req); e != nil {
		t.Fatal(e)
	}
	for _, r := range []hostport.Request{{Command: " "}, {Command: "x\x00"}, {Command: "true", Env: map[string]string{"A=B": "x"}}, {Command: "true", Env: map[string]string{"1A": "x"}}} {
		if !errors.Is(validate(o, r), execcontract.ErrInvalid) {
			t.Fatal("invalid request accepted")
		}
	}
}
