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

func TestModelControlNativeShapes(t *testing.T) {
	empty, count := "", 0
	r := execcontract.Result{SessionID: "p", Status: "running", OutputTail: &empty, OutputChars: &count}
	got, err := ModelPollReply(r, "")
	want := `{"durationMs":0,"exitCode":null,"exitSignal":null,"failureKind":null,"sessionId":"p","status":"running","stderr":"","stdout":"","tail":"","totalOutputChars":0,"truncated":false}`
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	got, err = ModelPollReply(r, "automatic")
	if err != nil || !strings.Contains(got, `"completionDelivery":"automatic"`) {
		t.Fatal(got, err)
	}
	r.Stdout = "duplicate"
	if _, err = ModelPollReply(r, "automatic"); err == nil {
		t.Fatal("duplicate completion payload")
	}
	got, err = ModelKillReply(r)
	if err != nil || got != `{"exitCode":null,"exitSignal":null,"failureKind":null,"sessionId":"p","status":"running"}` {
		t.Fatal(got, err)
	}
	for _, eof := range []bool{false, true} {
		got, err = ModelInputReply(hostport.InputResult{SessionID: "p", BytesWritten: 3, StdinClosed: eof})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		json.Unmarshal([]byte(got), &fields)
		if len(fields) != 4 || fields["eof"] != eof || fields["status"] != "ok" || fields["bytesWritten"] != float64(3) {
			t.Fatal(fields)
		}
	}
}
func TestModelPollBoundsAndUnknowns(t *testing.T) {
	tail, count := "尾\x00", 50000
	r := execcontract.Result{SessionID: "p", Status: "failed", FailureKind: "outcome_unknown", Stdout: strings.Repeat("字", 50000), OutputTail: &tail, OutputChars: &count}
	got, err := ModelPollReply(r, "")
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	json.Unmarshal([]byte(got), &fields)
	if fields["truncated"] != true || fields["totalOutputChars"] != float64(50000) || fields["tail"] != "尾�" || len(fields["stdout"].(string)) > 32768 {
		t.Fatal("lost bounded host observation")
	}
	if *r.OutputTail != tail || len(r.Stdout) != 150000 {
		t.Fatal("mutated input")
	}
	for _, mode := range []string{"metadata", "status", "delivery"} {
		t.Run(mode, func(t *testing.T) {
			bad := r
			delivery := ""
			switch mode {
			case "metadata":
				bad.OutputChars = nil
			case "status":
				bad.Status = "killed"
			case "delivery":
				delivery = "queued"
			}
			if _, e := ModelPollReply(bad, delivery); e == nil {
				t.Fatal("accepted unsupported observation")
			}
		})
	}
	signal := 15
	r.SignalNumber = &signal
	r.FailureKind = "exit_error"
	got, err = ModelKillReply(r)
	if err != nil || !strings.Contains(got, `"exitSignal":15`) || !strings.Contains(got, `"failureKind":"subprocess.sigterm"`) {
		t.Fatal(got, err)
	}
}

func TestModelClearNativeShape(t *testing.T) {
	got, err := ModelClearReply("p")
	if err != nil || got != `{"sessionId":"p","status":"cleared"}` {
		t.Fatal(got, err)
	}
	if _, err = ModelClearReply(""); err == nil {
		t.Fatal("empty process id")
	}
}
