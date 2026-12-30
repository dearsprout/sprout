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

func TestResourceCountersPreserveUnknown(t *testing.T) {
	for _, value := range []string{"", "-1", "18446744073709551616", "unknown"} {
		if positiveNumber(value) != nil {
			t.Fatalf("invalid counter became measured: %q", value)
		}
	}
	if n := counter("usage_usec 42\nuser_usec 10\n", "usage_usec"); n == nil || *n != 42 {
		t.Fatal("CPU counter not read")
	}
	if counter("user_usec 0\n", "throttled_usec") != nil {
		t.Fatal("missing counter became zero")
	}
	zero := int64(0)
	u := &execcontract.ResourceUsage{OOMKills: &zero}
	copy := copyUsage(u)
	*copy.OOMKills = 1
	if *u.OOMKills != 0 {
		t.Fatal("returned usage aliases owned state")
	}
	wire, _ := json.Marshal(u)
	if !strings.Contains(string(wire), `"oomKills":0`) || !strings.Contains(string(wire), `"cpuUsageUsec":null`) {
		t.Fatal("zero and unknown conflated")
	}
}

func TestSnapshotsAreOwnedCopiesAndKeepLegacyUnknowns(t *testing.T) {
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	command, pid, cpu := "printf 中文", 123, int64(42)
	p := &process{r: record{Owner: o, Command: &command, PID: &pid, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "completed", Resources: &execcontract.ResourceUsage{CPUUsageUsec: &cpu}}, StdoutBytes: []byte("中文"), StderrBytes: []byte("!")}}
	m := &Manager{processes: map[string]*process{hostport.ProcessID(o): p}}
	list := m.Snapshots(o)
	if len(list) != 1 || list[0].TotalOutputChars != 3 || *list[0].PID != 123 {
		t.Fatal("wrong snapshot")
	}
	*list[0].Command = "changed"
	*list[0].PID = 0
	*list[0].Resources.CPUUsageUsec = 0
	if *p.r.Command != command || *p.r.PID != 123 || *p.r.Result.Resources.CPUUsageUsec != 42 {
		t.Fatal("snapshot mutated manager")
	}
	if len(m.Snapshots(hostport.Owner{SessionID: "s", AgentID: "foreign"})) != 0 {
		t.Fatal("cross-agent list leak")
	}
	p.r.Command = nil
	p.r.PID = nil
	p.r.Result.Resources = nil
	wire, _ := json.Marshal(m.Snapshots(o))
	for _, field := range []string{`"command":null`, `"pid":null`, `"resources":null`} {
		if !strings.Contains(string(wire), field) {
			t.Fatal("legacy metadata fabricated", field)
		}
	}
	p.r.Cleared = true
	if len(m.Snapshots(o)) != 0 {
		t.Fatal("cleared process reappeared")
	}
}

// Historical process.list has null while running and a boolean after wait.
// Old records without the measurement stay unknown even when terminal.
func TestSnapshotCoreDumpObservation(t *testing.T) {
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	for _, status := range []string{"running", "completed", "failed"} {
		for _, known := range []bool{false, true} {
			for _, dumped := range []bool{false, true} {
				p := &process{r: record{Owner: o, Result: execcontract.Result{Status: status}}}
				if known {
					value := dumped
					p.r.CoreDumped = &value
				}
				raw, err := json.Marshal(p.r)
				if err != nil {
					t.Fatal(err)
				}
				// Persist and reopen the metadata, including a measured false.
				if err := json.Unmarshal(raw, &p.r); err != nil {
					t.Fatal(err)
				}
				m := &Manager{processes: map[string]*process{"p": p}}
				got := m.Snapshots(o)[0]
				wire, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				if !known {
					if got.CoreDumped != nil || !strings.Contains(string(wire), `"coreDumped":null`) {
						t.Fatalf("unknown became measured: %s", wire)
					}
				} else {
					if got.CoreDumped == nil || *got.CoreDumped != dumped {
						t.Fatalf("measurement lost: %s", wire)
					}
					*got.CoreDumped = !dumped
					if *p.r.CoreDumped != dumped {
						t.Fatal("snapshot aliases observation")
					}
				}
			}
		}
	}
}

func TestOutputMetadataCurrentReceipt(t *testing.T) {
	o := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: "x"}
	no := false
	p := &process{r: record{Owner: o, CoreDumped: &no, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "completed"}, Output: []byte("out\nerr\x00"), StdoutBytes: []byte("out\n"), StderrBytes: []byte("err\x00")}}
	m := &Manager{processes: map[string]*process{hostport.ProcessID(o): p}}
	p.r.OutputVersion = 1
	got := m.result(p)
	if got.OutputTail == nil || *got.OutputTail != "out\nerr\x00" || got.OutputChars == nil || *got.OutputChars != 8 || got.CoreDumped == nil || *got.CoreDumped {
		t.Fatalf("missing host observation: %+v", got)
	}
	*got.CoreDumped = true
	*got.OutputTail = "mutation"
	if *m.result(p).CoreDumped || *m.result(p).OutputTail != "out\nerr\x00" {
		t.Fatal("observations alias host")
	}
}
