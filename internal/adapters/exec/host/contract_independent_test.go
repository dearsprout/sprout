package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
	"testing"
)

func TestContractIndependentLegacyResultWire(t *testing.T) {
	// Literal pre-telemetry wire bytes bind the hash input, not a regenerated type.
	legacy := []byte(`{"sessionId":"old-id","status":"completed","cwd":"/home/sprout","stdout":"中文","stderr":"","exitCode":0,"exitSignal":"","failureKind":"","durationMs":17,"truncated":false,"backgroundedAfterMs":0}`)
	var r execcontract.Result
	if e := json.Unmarshal(legacy, &r); e != nil {
		t.Fatal(e)
	}
	encoded, e := json.Marshal(r)
	if e != nil || !bytes.Equal(encoded, legacy) {
		t.Fatalf("legacy receipt hash input changed: %s %v", encoded, e)
	}
	if r.Resources != nil {
		t.Fatal("legacy counter fabricated")
	}
	var keys map[string]any
	b, e := json.Marshal(execcontract.ResourceUsage{})
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &keys); e != nil {
		t.Fatal(e)
	}
	want := []string{"cpuThrottledUsec", "cpuUsageUsec", "memoryPeakBytes", "oomKills", "sharedCpuMillis", "sharedMemoryLimitBytes"}
	if len(keys) != len(want) {
		t.Fatal(keys)
	}
	for _, k := range want {
		v, ok := keys[k]
		if !ok || v != nil {
			t.Fatal("missing counter not explicit null", k, v)
		}
	}
}

func TestContractIndependentSnapshotIdentityAndCopies(t *testing.T) {
	m := &Manager{processes: map[string]*process{}}
	command, pid, zero := "synthetic-secret", 12345, int64(0)
	for _, o := range []hostport.Owner{{SessionID: "session-A", AgentID: "agent-A", ActionID: "1"}, {SessionID: "session-B", AgentID: "agent-A", ActionID: "2"}, {SessionID: "session-A", AgentID: "agent-B", ActionID: "3"}} {
		code := 0
		id := hostport.ProcessID(o)
		m.processes[id] = &process{r: record{Owner: o, Command: &command, PID: &pid, Result: execcontract.Result{SessionID: id, Status: "completed", ExitCode: &code, Resources: &execcontract.ResourceUsage{CPUUsageUsec: &zero, OOMKills: &zero}}, StdoutBytes: []byte("中\xff"), StderrBytes: []byte("🙂"), PTY: true, Background: true}}
	}
	o := hostport.Owner{SessionID: "session-A", AgentID: "agent-A", ActionID: "different-call"}
	s := m.Snapshots(o)
	if len(s) != 1 || s[0].ID != hostport.ProcessID(hostport.Owner{SessionID: "session-A", AgentID: "agent-A", ActionID: "1"}) || s[0].TotalOutputChars != 3 {
		t.Fatalf("identity/character count: %+v", s)
	}
	wireSnapshot, _ := json.Marshal(s[0])
	var snapshotKeys map[string]any
	if e := json.Unmarshal(wireSnapshot, &snapshotKeys); e != nil {
		t.Fatal(e)
	}
	expectedKeys := []string{"id", "command", "pid", "cwd", "status", "exitCode", "exitSignal", "failureKind", "coreDumped", "backgrounded", "durationMs", "totalOutputChars", "truncated", "pty", "resources"}
	if len(snapshotKeys) != len(expectedKeys) {
		t.Fatal("snapshot key count", snapshotKeys)
	}
	for _, k := range expectedKeys {
		if _, ok := snapshotKeys[k]; !ok {
			t.Fatal("missing snapshot key", k)
		}
	}
	*s[0].Command = "mutated"
	*s[0].PID = 1
	*s[0].ExitCode = 99
	*s[0].Resources.CPUUsageUsec = 999
	*s[0].Resources.OOMKills = 999
	again := m.Snapshots(o)
	if *again[0].Command != command || *again[0].PID != pid || *again[0].ExitCode != 0 || *again[0].Resources.CPUUsageUsec != 0 || *again[0].Resources.OOMKills != 0 {
		t.Fatal("snapshot aliases manager or shared fields")
	}
	if len(m.Snapshots(hostport.Owner{})) != 0 {
		t.Fatal("anonymous snapshot leak")
	}
	p := m.processes[s[0].ID]
	p.r.Command = nil
	p.r.PID = nil
	p.r.Result.Resources = nil
	wire, _ := json.Marshal(m.Snapshots(o))
	for _, v := range [][]byte{[]byte(`"command":null`), []byte(`"pid":null`), []byte(`"resources":null`)} {
		if !bytes.Contains(wire, v) {
			t.Fatal(string(wire))
		}
	}
	p.r.Cleared = true
	if len(m.Snapshots(o)) != 0 {
		t.Fatal("clear exposed metadata")
	}
}

func TestContractIndependentConcurrentSnapshotClose(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	command, pid, cpu := "synthetic", 999, int64(42)
	p := &process{r: record{Owner: o, Command: &command, PID: &pid, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "completed", Resources: &execcontract.ResourceUsage{CPUUsageUsec: &cpu}}}}
	m := &Manager{root: root, processes: map[string]*process{hostport.ProcessID(o): p}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				for _, s := range m.Snapshots(o) {
					*s.Command = "local"
					*s.Resources.CPUUsageUsec = 0
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if e := m.Close(); e != nil {
			t.Error(e)
		}
	}()
	wg.Wait()
	if len(m.Snapshots(o)) != 0 || *p.r.Command != "synthetic" || *p.r.Result.Resources.CPUUsageUsec != 42 {
		t.Fatal("closed/mutation isolation broken")
	}
}
