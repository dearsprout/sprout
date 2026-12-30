package process

import (
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"

	"bytes"
	"encoding/json"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestToolReplyPreservesBoundedWire(t *testing.T) {
	for _, output := range []string{"before\x00after", strings.Repeat("字", 15000), strings.Repeat("\x01", 40000), strings.Repeat("x", 32767) + "字", "bad\xffbyte"} {
		original := execcontract.Result{Status: "completed", Stdout: output, Stderr: output}
		got := ToolReply(original)
		if original.Stdout != output || !utf8.ValidString(got.Stdout) || strings.ContainsRune(got.Stdout, 0) || len(got.Stdout) > 32768 || len(got.Stderr) > 32768 {
			t.Fatal("invalid output normalization or mutation")
		}
		wire, err := json.Marshal(got)
		if err != nil || len(wire) >= 512<<10 {
			t.Fatalf("wire exceeded model envelope: %d, %v", len(wire), err)
		}
		if len(output) > 32768 && !got.Truncated {
			t.Fatal("truncation not reported")
		}
		if twice, _ := json.Marshal(ToolReply(got)); !bytes.Equal(wire, twice) {
			t.Fatal("normalization is not stable")
		}
	}
}

func TestCallDigestDoesNotNormalizeArguments(t *testing.T) {
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"printf x", "stdin":"a b"}`, ID: "call", Name: "process.exec"}, Step: 1}
	for _, change := range []func(*rttool.Call){func(c *rttool.Call) { c.ID += "x" }, func(c *rttool.Call) { c.Name = "process" }, func(c *rttool.Call) { c.Step++ }, func(c *rttool.Call) { c.Arguments = strings.ReplaceAll(c.Arguments, "a b", "ab") }} {
		other := call
		change(&other)
		if bytes.Equal(processdata.CallDigest(call), processdata.CallDigest(other)) {
			t.Fatal("distinct calls share admission digest")
		}
	}
}
