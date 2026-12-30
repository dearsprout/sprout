package process

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"encoding/json"
	"strings"
	"testing"
)

func controlIndependentObject(t *testing.T, raw string, e error) map[string]any {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	if e = json.Unmarshal([]byte(raw), &out); e != nil {
		t.Fatal(e)
	}
	return out
}

func TestControlIndependentNativeReplyKeys(t *testing.T) {
	zero, signal, count := 0, 15, 8
	tail := "tail"
	no := false
	for _, mode := range []string{"running", "completed", "signal", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			r := execcontract.Result{SessionID: "owned-process", Status: mode, ExitCode: &zero, OutputTail: &tail, OutputChars: &count, Stdout: "out", Stderr: "err", Cwd: "private-cwd", CoreDumped: &no}
			if mode == "running" {
				r.ExitCode = nil
			}
			if mode == "signal" {
				r.Status = "failed"
				r.ExitCode = nil
				r.SignalNumber = &signal
				r.FailureKind = "exit_error"
			}
			if mode == "timeout" {
				r.Status = "failed"
				r.FailureKind = "timeout"
			}
			raw, e := ModelPollReply(r, "")
			poll := controlIndependentObject(t, raw, e)
			for _, key := range []string{"status", "sessionId", "exitCode", "exitSignal", "failureKind", "stdout", "stderr", "durationMs", "truncated", "totalOutputChars", "tail"} {
				if _, ok := poll[key]; !ok {
					t.Fatal("missing required poll field", key)
				}
			}
			if len(poll) != 11 || poll["stdout"] != "out" || poll["stderr"] != "err" {
				t.Fatal("poll shape", poll)
			}
			raw, e = ModelKillReply(r)
			kill := controlIndependentObject(t, raw, e)
			if len(kill) != 5 || kill["status"] != r.Status || kill["sessionId"] != "owned-process" {
				t.Fatal("kill shape", kill)
			}
			for _, key := range []string{"exitCode", "exitSignal", "failureKind"} {
				if !reflectValuesEqual(poll[key], kill[key]) {
					t.Fatal("exit projection disagrees", key)
				}
			}
			if mode == "signal" && (poll["exitSignal"] != float64(15) || poll["failureKind"] != "subprocess.sigterm") {
				t.Fatal("signal type/mapping", poll)
			}
			if mode == "timeout" && poll["failureKind"] != "timeout" {
				t.Fatal("host failure replaced", poll)
			}
			r.Resources = &execcontract.ResourceUsage{}
			raw, e = ModelPollReply(r, "")
			poll = controlIndependentObject(t, raw, e)
			if len(poll) != 12 || poll["resources"] == nil {
				t.Fatal("known resource object omitted")
			}
		})
	}
}
func reflectValuesEqual(a, b any) bool {
	ar, _ := json.Marshal(a)
	br, _ := json.Marshal(b)
	return string(ar) == string(br)
}

func TestControlIndependentInputAndClearFields(t *testing.T) {
	for _, eof := range []bool{false, true} {
		raw, e := ModelInputReply(hostport.InputResult{SessionID: "p", BytesWritten: 0, StdinClosed: eof})
		got := controlIndependentObject(t, raw, e)
		if len(got) != 4 || got["status"] != "ok" || got["sessionId"] != "p" || got["bytesWritten"] != float64(0) || got["eof"] != eof {
			t.Fatal("write/send_keys shape", got)
		}
	}
	raw, e := ModelClearReply("p")
	got := controlIndependentObject(t, raw, e)
	if len(got) != 2 || got["status"] != "cleared" || got["sessionId"] != "p" {
		t.Fatal("clear shape", got)
	}
	if _, e = ModelClearReply(""); e == nil {
		t.Fatal("empty clear accepted")
	}
	if _, e = ModelInputReply(hostport.InputResult{SessionID: "p", BytesWritten: -1}); e == nil {
		t.Fatal("negative write accepted")
	}
}

func TestControlIndependentPollProjectionBoundary(t *testing.T) {
	tail := "尾\x00"
	n := 40000
	r := execcontract.Result{SessionID: "p", Status: "running", Stdout: strings.Repeat("字", 40000), OutputTail: &tail, OutputChars: &n}
	raw, e := ModelPollReply(r, "")
	got := controlIndependentObject(t, raw, e)
	if got["tail"] != "尾�" || got["totalOutputChars"] != float64(n) || got["truncated"] != true || len(got["stdout"].(string)) > 32768 {
		t.Fatal("bounded observation changed")
	}
	if *r.OutputTail != "尾\x00" || len(r.Stdout) != 120000 {
		t.Fatal("host observation mutated")
	}
	if _, e = ModelPollReply(r, "automatic"); e == nil {
		t.Fatal("automatic duplicated output")
	}
	empty := ""
	r.Stdout = ""
	r.OutputTail = &empty
	raw, e = ModelPollReply(r, "automatic")
	got = controlIndependentObject(t, raw, e)
	if got["completionDelivery"] != "automatic" || len(got) != 12 {
		t.Fatal("delivery value not exact optional string", got)
	}
	r.OutputChars = nil
	if _, e = ModelPollReply(r, ""); e == nil {
		t.Fatal("legacy missing count invented")
	}
}
