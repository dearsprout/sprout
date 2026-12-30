package host

import (
	"encoding/json"
	"os"
	"testing"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func TestLinuxResourceSnapshotsSurviveHostReopen(t *testing.T) {
	m, cfg, owner := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 32, CPUQuotaMicros: 50000, CPUPeriodMicros: 100000})
	request := hostport.Request{Command: "printf '中文!'; i=0; while test $i -lt 2000; do i=$((i+1)); done", YieldMS: intp(2000)}
	r, err := m.Exec(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "completed" || r.Resources == nil || r.Resources.CPUUsageUsec == nil || *r.Resources.CPUUsageUsec <= 0 || r.Resources.MemoryPeakBytes == nil || *r.Resources.MemoryPeakBytes <= 0 || r.Resources.OOMKills == nil || *r.Resources.OOMKills != 0 {
		t.Fatalf("missing real terminal counters: %+v", r.Resources)
	}
	if *r.Resources.SharedMemoryLimitBytes != cfg.Limits.MemoryBytes {
		t.Fatal("memory budget differs from enforced pool")
	}
	list := m.Snapshots(owner)
	if len(list) != 1 || list[0].Command == nil || *list[0].Command != request.Command || list[0].PID == nil || *list[0].PID <= 0 || list[0].TotalOutputChars != 3 {
		t.Fatalf("metadata missing: %+v", list)
	}
	wire, _ := json.Marshal(list)
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	m2, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	reopened, _ := json.Marshal(m2.Snapshots(owner))
	if string(reopened) != string(wire) {
		t.Fatal("terminal snapshot changed across reopen")
	}
	if err = m2.Clear(owner, r.SessionID); err != nil {
		t.Fatal(err)
	}
	if len(m2.Snapshots(owner)) != 0 {
		t.Fatal("cleared snapshot exposed command")
	}
	if err = m2.Ack(owner, r.SessionID); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(cfg.StateDir + "/" + r.SessionID + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err = json.Unmarshal(stored, &record); err != nil {
		t.Fatal(err)
	}
	if _, present := record["command"]; present {
		t.Fatal("cleared acknowledged receipt retained command")
	}
	if _, present := record["pid"]; present {
		t.Fatal("cleared acknowledged receipt retained PID")
	}
}

func TestLinuxUsageMissingFilesStayUnknown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/cpu.stat", []byte("usage_usec 12\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	g := &processGroup{root: root}
	u := g.usage(nil)
	if u.CPUUsageUsec == nil || *u.CPUUsageUsec != 12 || u.CPUThrottledUsec != nil || u.MemoryPeakBytes != nil || u.OOMKills != nil {
		t.Fatalf("unknown counter invented: %+v", u)
	}
}
