//go:build linux

package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func TestContractIndependentLiveUsageAndClose(t *testing.T) {
	m, c, o := tiManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 24, CPUQuotaMicros: 20000, CPUPeriodMicros: 100000})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf READY; sleep 2", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	tiReady(t, m, o, r.SessionID, "READY")
	s := m.Snapshots(o)
	if len(s) != 1 || s[0].Resources == nil || s[0].Resources.CPUUsageUsec == nil || *s[0].Resources.CPUUsageUsec <= 0 || s[0].Resources.MemoryPeakBytes == nil || *s[0].Resources.MemoryPeakBytes <= 0 || s[0].Resources.SharedCPUMillis == nil || *s[0].Resources.SharedCPUMillis != 200 {
		t.Fatalf("live counters absent: %+v", s)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				m.Snapshots(o)
				m.List(o)
				m.Outcome(o)
			}
		}()
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	if len(m.Snapshots(o)) != 0 {
		t.Fatal("closed host leaks snapshots")
	}
	reopened, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	s = reopened.Snapshots(o)
	if len(s) != 1 || s[0].Status != "failed" || s[0].FailureKind == nil || *s[0].FailureKind != "host_closed" || s[0].Resources == nil || s[0].Resources.CPUUsageUsec == nil || s[0].Resources.MemoryPeakBytes == nil {
		t.Fatalf("terminal counters lost on Close/reopen: %+v", s)
	}
	if _, e = os.Stat(filepath.Join(reopened.groups.path, r.SessionID)); !os.IsNotExist(e) {
		t.Fatal("terminal cgroup remained", e)
	}
}

func TestContractIndependentTelemetryReceiptPersistence(t *testing.T) {
	m, c, o := tiManager(t, ResourceLimits{MemoryBytes: 48 << 20, Processes: 16})
	tiCopyProbe(t, c)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "./probe -test.run=^TestTerminalIndependentProbe$", Env: map[string]string{"TI_MODE": "memory", "GOMAXPROCS": "1"}, YieldMS: intp(3000)})
	if e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.FailureKind != "memory_limit" || r.Resources == nil || r.Resources.OOMKills == nil || *r.Resources.OOMKills < 1 {
		t.Fatalf("OOM resource not retained: %+v", r)
	}
	before, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	restored, e := reopened.Outcome(o)
	if e != nil {
		t.Fatal(e)
	}
	after, _ := json.Marshal(restored)
	if string(before) != string(after) {
		t.Fatal("resource receipt/hash changed after reopen", string(before), string(after))
	}
	*restored.Resources.OOMKills = 1000
	fresh, e := reopened.Outcome(o)
	if e != nil || *fresh.Resources.OOMKills == 1000 {
		t.Fatal("Outcome exposes mutable counter", e)
	}
	if e = reopened.Clear(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	if len(reopened.Snapshots(o)) != 0 {
		t.Fatal("Clear leaked snapshot")
	}
	preserved, e := reopened.Outcome(o)
	if e != nil {
		t.Fatal(e)
	}
	hidden, _ := json.Marshal(preserved)
	if string(hidden) != string(before) {
		t.Fatal("Clear modified unacked resource receipt hash")
	}
	if e = reopened.Ack(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	disk, e := os.ReadFile(filepath.Join(c.StateDir, r.SessionID+".json"))
	if e != nil {
		t.Fatal(e)
	}
	var payload map[string]json.RawMessage
	if e = json.Unmarshal(disk, &payload); e != nil {
		t.Fatal(e)
	}
	if _, ok := payload["command"]; ok {
		t.Fatal("acknowledged cleared record retains command")
	}
	if _, ok := payload["pid"]; ok {
		t.Fatal("acknowledged cleared record retains PID")
	}
	if e = reopened.Close(); e != nil {
		t.Fatal(e)
	}
	final, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer final.Close()
	if len(final.Snapshots(o)) != 0 || len(final.Completions(o)) != 0 {
		t.Fatal("clear/ack resurfaced after reopen")
	}
	final.mu.Lock()
	cleared := final.processes[r.SessionID].r
	final.mu.Unlock()
	if cleared.Command != nil || cleared.PID != nil {
		t.Fatal("private metadata restored after reclamation")
	}
}

func TestContractIndependentLegacyRestoreNoPIDControl(t *testing.T) {
	// Synthetic state uses this test process's actual PID. Restore must never use
	// the display PID for control, nor fill new telemetry into an old receipt.
	m, c, o := tiManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 16})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf old", YieldMS: intp(1000)})
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(c.StateDir, r.SessionID+".json")
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var recordMap map[string]json.RawMessage
	if e = json.Unmarshal(b, &recordMap); e != nil {
		t.Fatal(e)
	}
	delete(recordMap, "command")
	pid, _ := json.Marshal(os.Getpid())
	recordMap["pid"] = pid
	var resultMap map[string]json.RawMessage
	if e = json.Unmarshal(recordMap["result"], &resultMap); e != nil {
		t.Fatal(e)
	}
	delete(resultMap, "resources")
	recordMap["result"], _ = json.Marshal(resultMap)
	b, _ = json.Marshal(recordMap)
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	s := reopened.Snapshots(o)
	if len(s) != 1 || s[0].Command != nil || s[0].PID == nil || *s[0].PID != os.Getpid() || s[0].Resources != nil {
		t.Fatal("legacy fields fabricated", s)
	}
	if _, e = reopened.Kill(t.Context(), o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	// A terminated legacy receipt remains nil despite a configured resource pool.
	restored, e := reopened.Outcome(o)
	if e != nil || restored.Resources != nil {
		t.Fatal(restored, e)
	}
}

func TestContractIndependentMetadataFailureStopsSpawnedProcess(t *testing.T) {
	if os.Getenv("SPROUT_TEST_BWRAP") == "" || os.Getenv("SPROUT_TEST_CGROUP") == "" {
		t.Skip("requires Linux resource host")
	}
	d := t.TempDir()
	o := hostport.Owner{SessionID: "metadata-failure", AgentID: "agent", ActionID: "effect"}
	id := hostport.ProcessID(o)
	c := Config{AssistantHome: filepath.Join(d, "public"), StateDir: filepath.Join(d, "private"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), InstanceID: "0123456789abcdef0123456789abcdef", CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP"), Limits: ResourceLimits{MemoryBytes: 64 << 20, Processes: 16}, MaxDuration: 3 * time.Second}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	// Observe the initial committed intent before blocking subsequent save.
	// A fixed 3000-file synthetic workspace gives the injector a launch-boundary
	// interval; PID presence below verifies that a real child was started.
	for i := range 3000 {
		if e = os.WriteFile(filepath.Join(c.AssistantHome, fmt.Sprintf("fixture-%04d", i)), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	blocker := filepath.Join(c.StateDir, id+".json.new")
	injected := make(chan error, 1)
	go func() {
		until := time.Now().Add(2 * time.Second)
		for time.Now().Before(until) {
			if _, e := os.Stat(filepath.Join(c.StateDir, id+".json")); e == nil {
				injected <- os.MkdirAll(filepath.Join(blocker, "nonempty"), 0700)
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
		injected <- fmt.Errorf("initial intent was not observed")
	}()
	r, e := m.Start(t.Context(), o, hostport.Request{Command: ": CONTRACT_METADATA_FAILURE; sleep 1; touch survived", Background: true})
	if injectionErr := <-injected; injectionErr != nil {
		t.Fatal(injectionErr)
	}
	if e == nil {
		t.Fatal("invalid fault injection: metadata save completed before blocker", r)
	}
	m.mu.Lock()
	p := m.processes[id]
	m.mu.Unlock()
	if p == nil {
		t.Fatal("lost intent")
	}
	select {
	case <-p.done:
	case <-time.After(4 * time.Second):
		t.Fatal("spawned process not ended")
	}
	m.mu.Lock()
	status, pe := p.r.Result.Status, p.err
	m.mu.Unlock()
	if status != "failed" || pe == nil {
		t.Fatal(status, pe)
	}
	if p.cmd == nil || p.cmd.Process == nil || p.r.PID == nil {
		t.Fatal("fault did not hit post-launch metadata save")
	}
	t.Log("post-launch metadata save failed; tracked child terminated and leaf removed")
	if _, e = os.Stat(filepath.Join(c.AssistantHome, "survived")); !os.IsNotExist(e) {
		t.Fatal("untracked command survived metadata error", e)
	}
	if _, e = os.Stat(filepath.Join(m.groups.path, id)); !os.IsNotExist(e) {
		t.Fatal("metadata failure leaked resource leaf", e)
	}
	if e = os.RemoveAll(blocker); e != nil {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	restored, e := reopened.Outcome(o)
	if e != nil || restored.Status != "failed" || restored.FailureKind != "outcome_unknown" {
		t.Fatal(restored, e)
	}
	if _, e = reopened.Start(t.Context(), o, hostport.Request{Command: ": CONTRACT_METADATA_FAILURE; sleep 1; touch survived", Background: true}); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(c.AssistantHome, "survived")); !os.IsNotExist(e) {
		t.Fatal("failed metadata intent replayed")
	}
	if len(reopened.Completions(o)) != 1 {
		t.Fatal("failed metadata recovery completion missing")
	}
}

func TestContractIndependentMissingCounterAndClosedRoot(t *testing.T) {
	d := t.TempDir()
	if e := os.WriteFile(filepath.Join(d, "cpu.stat"), []byte("usage_usec 7\nthrottled_usec -1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(d)
	if e != nil {
		t.Fatal(e)
	}
	g := &processGroup{root: root}
	u := g.usage(nil)
	if u.CPUUsageUsec == nil || *u.CPUUsageUsec != 7 || u.CPUThrottledUsec != nil || u.OOMKills != nil || u.MemoryPeakBytes != nil {
		t.Fatal(u)
	}
	if e = root.Close(); e != nil {
		t.Fatal(e)
	}
	u = g.usage(nil)
	b, _ := json.Marshal(u)
	if strings.Contains(string(b), ":0") || !strings.Contains(string(b), `"cpuUsageUsec":null`) {
		t.Fatal("closed resource root fabricated data", string(b))
	}
}
