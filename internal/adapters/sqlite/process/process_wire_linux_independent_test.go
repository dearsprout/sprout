package process_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type countedHost struct {
	*hostexec.Manager
	starts atomic.Int32
}

func (h *countedHost) Start(ctx context.Context, o hostport.Owner, r hostport.Request) (execcontract.Result, error) {
	h.starts.Add(1)
	return h.Manager.Start(ctx, o, r)
}

// Real bwrap + cgroup processes, durable host state and an isolated SQLite
// instance. Only this compiled test and synthetic inputs go to the Linux host.
func TestWireIndependentLinuxModelEndToEnd(t *testing.T) {
	if os.Getenv("SPROUT_TEST_BWRAP") == "" {
		t.Skip("requires confined Linux test host")
	}
	for _, background := range []bool{false, true} {
		t.Run(map[bool]string{false: "foreground", true: "background"}[background], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			dir := t.TempDir()
			config := hostexec.Config{AssistantHome: filepath.Join(dir, "workspace"), StateDir: filepath.Join(dir, "host"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP")}
			host, err := hostexec.Open(ctx, config)
			sqltest.Require(t, err)
			defer host.Close()
			tracked := &countedHost{Manager: host}
			coordinator, err := processrun.Open(ctx, tracked, s)
			sqltest.Require(t, err)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "real exec reply"})
			sqltest.Require(t, err)
			work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "synthetic exec"})
			sqltest.Require(t, err)
			work, err = s.Claim(ctx, "real-host", time.Minute)
			sqltest.Require(t, err)
			command, yield := "cat input", 2000
			if background {
				command, yield = "cat", 0
			} else {
				sqltest.Require(t, os.WriteFile(filepath.Join(config.AssistantHome, "input"), []byte(strings.Repeat("🙂", 15000)+"synthetic\x00result"), 0600))
			}
			args, _ := json.Marshal(hostport.Request{Command: command, YieldMS: &yield})
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: string(args), ID: recorderr.NewID(), Name: "process.exec"}, Step: 1}
			cp, _ := json.Marshal(processCheckpoint(call))
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, cp))
			consumedExecFixture(t, s, work, call)
			replies := make([]string, 8)
			failures := make([]error, 8)
			var wg sync.WaitGroup
			for i := range replies {
				wg.Add(1)
				go func() { defer wg.Done(); replies[i], failures[i] = coordinator.ExecModel(ctx, work, call) }()
			}
			wg.Wait()
			want, _ := json.Marshal(replies[0])
			var projected map[string]any
			sqltest.Require(t, json.Unmarshal([]byte(replies[0]), &projected))
			if background {
				if projected["status"] != "running" {
					t.Fatal("wrong running shape", projected)
				}
			} else {
				if _, ok := projected["status"]; ok {
					t.Fatal("internal shape escaped", projected)
				}
				if projected["truncated"] != true || projected["totalOutputChars"] != float64(15016) {
					t.Fatal("truncation metadata", projected)
				}
			}
			for i, reply := range replies {
				sqltest.Require(t, failures[i])
				wire, _ := json.Marshal(reply)
				if string(wire) != string(want) {
					t.Fatal("concurrent retry changed tool wire")
				}
			}
			owner, err := s.RegisterProcess(ctx, work, call)
			if !background {
				// A settled obligation must refuse fresh registration; derive the
				// original owner from the already private receipt instead.
				if err == nil {
					t.Fatal("settled registration accepted")
				}
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT session_id,agent_id,action_id FROM process_receipts WHERE work_id=?1", work.ID).Scan(&owner.SessionID, &owner.AgentID, &owner.ActionID))
			} else {
				sqltest.Require(t, err)
				_, err = host.Write(ctx, owner, hostport.ProcessID(owner), "release", "synthetic\x00result", true)
				sqltest.Require(t, err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				result, err := host.Outcome(owner)
				sqltest.Require(t, err)
				if result.Status != "running" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("process did not finish")
				}
				time.Sleep(10 * time.Millisecond)
			}
			sqltest.Require(t, host.Deliver(ctx, coordinator))
			if tracked.starts.Load() != 1 {
				t.Fatal("repeated command", tracked.starts.Load())
			}
			// Reopen both durable boundaries after the command ended, while the
			// original tool is still marked in flight (no model checkpoint).
			sqltest.ExpireDelegationLease(t, s, ctx, work.ID)
			s.Close()
			host.Close()
			s2, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer s2.Close()
			h2, err := hostexec.Open(ctx, config)
			sqltest.Require(t, err)
			defer h2.Close()
			c2, err := processrun.Open(ctx, h2, s2)
			sqltest.Require(t, err)
			work, err = s2.Claim(ctx, "recovered-host", time.Minute)
			sqltest.Require(t, err)
			reply, err := c2.ExecModel(ctx, work, call)
			sqltest.Require(t, err)
			wire, _ := json.Marshal(reply)
			if string(wire) != string(want) {
				t.Fatal("restart changed original tool reply")
			}
			results, err := s2.ProcessResults(ctx, work, 0)
			sqltest.Require(t, err)
			count := 0
			if background {
				count = 1
			}
			if len(results) != count {
				t.Fatalf("runtime deliveries=%d want=%d", len(results), count)
			}
			if background && results[0].Result.Stdout != "synthetic\uFFFDresult" {
				t.Fatal("runtime lost full completion")
			}
		})
	}
}
