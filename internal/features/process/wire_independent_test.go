package process

import (
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"

	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWireIndependentProjectionBoundAndCopies(t *testing.T) {
	tail := "\x00" + strings.Repeat("尾", 1200) + "\xff"
	count := 1202
	full := execcontract.Result{SessionID: "p", Status: "completed", Stdout: strings.Repeat("\x01", 100000), Stderr: strings.Repeat("\x02", 100000), OutputTail: &tail, OutputChars: &count}
	raw, e := ModelExecReply(t.Context(), full)
	if e != nil {
		t.Fatal(e)
	}
	if len(raw) > 512<<10 || !utf8.ValidString(raw) {
		t.Fatal("wire budget violated")
	}
	var projected map[string]any
	if e = json.Unmarshal([]byte(raw), &projected); e != nil {
		t.Fatal(e)
	}
	if projected["totalOutputChars"] != float64(count) || projected["tail"] != "�"+strings.Repeat("尾", 1200)+"�" || projected["truncated"] != true {
		t.Fatal("observation lost")
	}
	if tail[0] != '\x00' || full.Stdout != strings.Repeat("\x01", 100000) {
		t.Fatal("projection mutated host raw data")
	}
	normalized := processdata.NormalizeOutput(full)
	*normalized.OutputTail = "changed"
	if *full.OutputTail != tail {
		t.Fatal("normalization shares pointer")
	}
}

func TestWireIndependentLogDoesNotMutateSource(t *testing.T) {
	lines := []string{"first\x00tail", "bad\xffutf8"}
	log := hostport.Log{Result: execcontract.Result{SessionID: "p", Status: "running"}, Lines: lines, Tail: "end\x00"}
	raw, e := ModelLogReply(log)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	if e = json.Unmarshal([]byte(raw), &out); e != nil {
		t.Fatal(e)
	}
	if out["exitCode"] != nil || out["exitSignal"] != nil || out["failureKind"] != nil || out["tail"] != "end�" {
		t.Fatal("unknown or unsafe projection", raw)
	}
	got := out["lines"].([]any)
	if got[0] != "first�tail" || got[1] != "bad�utf8" {
		t.Fatal("unsafe lines", raw)
	}
	if lines[0] != "first\x00tail" || lines[1] != "bad\xffutf8" || log.Tail != "end\x00" {
		t.Fatal("log projection mutated host")
	}
}

func TestWireIndependentListNullableAndSignal(t *testing.T) {
	signal := 15
	failure := "exit_error"
	no := false
	rows := []hostport.Snapshot{{ID: "running", Status: "running"}, {ID: "term", Status: "failed", ExitSignal: &signal, CoreDumped: &no, FailureKind: &failure}}
	raw, e := ModelListReply(rows)
	if e != nil {
		t.Fatal(e)
	}
	var out []map[string]any
	if e = json.Unmarshal([]byte(raw), &out); e != nil {
		t.Fatal(e)
	}
	if len(out) != 2 || out[0]["exitSignal"] != nil || out[0]["coreDumped"] != nil || out[1]["exitSignal"] != float64(15) || out[1]["coreDumped"] != false || out[1]["failureKind"] != "subprocess.sigterm" {
		t.Fatal("list unknown/signal incorrect", raw)
	}
	for _, row := range out {
		if _, ok := row["resources"]; ok {
			t.Fatal("unknown resources should be absent")
		}
		if len(row) != 14 {
			t.Fatal("list shape drift", row)
		}
	}
	if *rows[1].FailureKind != "exit_error" || *rows[1].ExitSignal != 15 {
		t.Fatal("projection mutated snapshot")
	}
	empty, e := ModelListReply(nil)
	if e != nil || empty != "[]" {
		t.Fatal("empty list", empty, e)
	}
}
