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

func TestModelExecNativeShapes(t *testing.T) {
	zero, one, signal, yield := 0, 1, 15, 10000
	no, yes := false, true
	cases := []struct {
		name string
		r    execcontract.Result
		want string
	}{
		{"empty success", execcontract.Result{Status: "completed", Cwd: "/srv/shared/assistant/workspace", ExitCode: &zero, CoreDumped: &no}, `{"cwd":"/srv/shared/assistant/workspace","durationMs":0,"exitCode":0}`},
		{"nonzero", execcontract.Result{Status: "failed", ExitCode: &one, FailureKind: "exit_error", Stderr: "bad"}, `{"cwd":"","durationMs":0,"exitCode":1,"failureKind":"subprocess.nonzero_exit","stderr":"bad"}`},
		{"signal", execcontract.Result{Status: "failed", SignalNumber: &signal, CoreDumped: &yes, FailureKind: "exit_error"}, `{"coreDumped":true,"cwd":"","durationMs":0,"exitCode":null,"exitSignal":15,"failureKind":"subprocess.sigterm"}`},
		{"background", execcontract.Result{SessionID: "p", Status: "running", Stdout: "not the running envelope", BackgroundedAfterMS: &yield}, `{"backgroundedAfterMs":10000,"note":"命令在 10000 ms 后仍在运行，已转入后台，完成后结果会自动送来。先做其他独立工作，不必等待、轮询或重跑。下次想在前台多等，可设 ` + "`yield_ms`" + `，最高 120000 ms；这只是前台等待上限，不代表命令存活时长。","sessionId":"p","status":"running"}`},
		{"unknown outcome", execcontract.Result{Status: "failed", FailureKind: "outcome_unknown"}, `{"cwd":"","durationMs":0,"exitCode":null,"failureKind":"outcome_unknown"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ModelExecReply(t.Context(), c.r)
			if err != nil || got != c.want {
				t.Fatalf("%s %v", got, err)
			}
		})
	}
}

func TestModelExecTruncatedPreservesHostObservation(t *testing.T) {
	count, tail := 42001, "stderr then stdout 最后"
	r := execcontract.Result{Status: "completed", SessionID: "p", Stdout: strings.Repeat("字", 42000), OutputChars: &count, OutputTail: &tail}
	text, err := ModelExecReply(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err = json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "p" || out["truncated"] != true || out["tail"] != tail || out["totalOutputChars"] != float64(count) {
		t.Fatal(out)
	}
	if len(out["stdout"].(string)) > 32768 || r.Stdout != strings.Repeat("字", 42000) {
		t.Fatal("budget or mutation")
	}
	r.OutputTail = nil
	if _, err = ModelExecReply(t.Context(), r); err == nil {
		t.Fatal("invented merged tail")
	}
}

func TestModelLogKeepsNullableFields(t *testing.T) {
	got, err := ModelLogReply(hostport.Log{Result: execcontract.Result{SessionID: "p", Status: "running"}, Limit: 200})
	want := `{"exitCode":null,"exitSignal":null,"failureKind":null,"limit":200,"lines":[],"nextOffset":0,"offset":0,"sessionId":"p","status":"running","tail":"","totalLines":0,"truncated":false}`
	if err != nil || got != want {
		t.Fatalf("%s %v", got, err)
	}
}

func TestModelListNullableExitAndResources(t *testing.T) {
	signal := 9
	got, err := ModelListReply([]hostport.Snapshot{{ID: "p", Status: "failed", ExitSignal: &signal}})
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err = json.Unmarshal([]byte(got), &rows); err != nil {
		t.Fatal(err)
	}
	row := rows[0]
	if row["exitSignal"] != float64(9) || row["failureKind"] != "subprocess.sigkill_or_oom" || row["coreDumped"] != nil || row["exitCode"] != nil {
		t.Fatal(row)
	}
	if _, present := row["resources"]; present {
		t.Fatal("unknown resource field was not omitted")
	}
	empty, err := ModelListReply(nil)
	if err != nil || empty != "[]" {
		t.Fatal(empty, err)
	}
}
