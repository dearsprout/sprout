package process_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestProcessModelReplyPersistsAndRecovers(t *testing.T) {
	for _, mode := range []string{"terminal", "running", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "model reply"})
			sqltest.Require(t, err)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			c := completionFor(o)
			c.Result.Stdout = "result"
			if mode == "running" {
				c.Result.Status = "running"
				c.Result.ExitCode = nil
				y := 10000
				c.Result.BackgroundedAfterMS = &y
			}
			if mode == "truncated" {
				c.Result.Stdout = strings.Repeat("字", 20000)
				tail := "最后\x00"
				n := 20000
				c.Result.OutputTail = &tail
				c.Result.OutputChars = &n
			}
			sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
			want, err := processrun.ModelExecReply(ctx, c.Result)
			sqltest.Require(t, err)

			// A retry through either API must preserve the first receipt format.
			sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
			sqltest.Require(t, s.CommitProcessReply(ctx, c))
			sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
			s.Close()
			reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer reopened.Close()
			w, err = reopened.Claim(ctx, "model-recovery", time.Minute)
			sqltest.Require(t, err)
			registry := toolspkg.New(reopened, nil, nil, nil, nil, nil)
			got, found, err := registry.RecoverInterruptedEffect(ctx, w, call)
			sqltest.Require(t, err)
			if !found || got != want {
				t.Fatalf("replay changed: %s want %s", got, want)
			}
			h := &recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{o: c.Result}, acks: map[hostport.Owner]bool{}}
			coordinator, err := processrun.Open(ctx, h, reopened)
			sqltest.Require(t, err)
			got, err = coordinator.ExecModel(ctx, w, call)
			sqltest.Require(t, err)
			if got != want || h.starts != 0 {
				t.Fatal("model replay restarted or reformatted")
			}
			changed := call
			changed.Arguments = `{"command":"changed"}`
			if _, _, err = reopened.ProcessModelReply(ctx, w, changed); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("different checkpoint admitted", err)
			}
			if mode != "legacy" {
				_, err = reopened.Pool.ExecContext(ctx, `UPDATE process_receipts SET model_reply_json='{"stdout":"forged"}' WHERE action_id=?1`, o.ActionID)
				sqltest.Require(t, err)
				if _, _, err = reopened.ProcessModelReply(ctx, w, call); !errors.Is(err, recorderr.ErrConflict) {
					t.Fatal("corrupt projection accepted", err)
				}
			}
		})
	}
}

func TestProcessModelReplyExecFirstReturn(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sess, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "first model return"})
	sqltest.Require(t, err)
	h := newIndependentStopHost()
	coordinator, err := processrun.Open(ctx, h, s)
	sqltest.Require(t, err)
	w, o, call := admittedProcessFixture(t, s, sess.ID)
	h.results[o] = completionFor(o).Result
	first, err := coordinator.ExecModel(ctx, w, call)
	sqltest.Require(t, err)
	got, found, err := s.ProcessModelReply(ctx, w, call)
	sqltest.Require(t, err)
	if !found || first != got || strings.Contains(first, `"status"`) || h.starts != 1 {
		t.Fatal("first reply mismatch", first, got, h.starts)
	}
	d := workdata.ToolExecutionDigest(w.ID, call.ID, call.Step)
	var version int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT model_reply_version FROM process_receipts WHERE action_id=?1`, hex.EncodeToString(d[:16])).Scan(&version))
	if version != 1 {
		t.Fatal(version)
	}
}

func processReplyTestSnapshot(t *testing.T, prefix string) prompt.Snapshot {
	t.Helper()
	root := t.TempDir()
	id := "process/background-note"
	base := promptdata.Block(id)
	body := prefix + base
	hash := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	sqltest.Require(t, os.MkdirAll(filepath.Join(root, "process"), 0700))
	sqltest.Require(t, os.WriteFile(filepath.Join(root, id+".md"), []byte(body), 0600))
	raw, err := json.Marshal(prompt.Manifest{Version: 1, Files: []prompt.File{{ID: id, BaseSHA256: hash(base), SHA256: hash(body)}}})
	sqltest.Require(t, err)
	sqltest.Require(t, os.WriteFile(filepath.Join(root, "manifest.json"), raw, 0600))
	_, err = prompt.Apply(root)
	sqltest.Require(t, err)
	catalog, err := prompt.Open(root)
	sqltest.Require(t, err)
	snapshot, err := catalog.Reload()
	sqltest.Require(t, err)
	return snapshot
}

func TestProcessModelReplyUsesDurablePromptRevision(t *testing.T) {
	savedSnapshot := processReplyTestSnapshot(t, "saved version: ")
	currentSnapshot := processReplyTestSnapshot(t, "current version: ")
	for _, bound := range []bool{false, true} {
		name := "unbound-rejected"
		if bound {
			name = "bound"
		}
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "prompt revision"})
			sqltest.Require(t, err)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET snapshot_id=NULL WHERE work_id=?1", w.ID)
			sqltest.Require(t, err)
			expectedSnapshot := prompt.Defaults()
			if bound {
				raw, err := json.Marshal(savedSnapshot)
				sqltest.Require(t, err)
				_, err = s.PinWorkPrompts(ctx, w, raw)
				sqltest.Require(t, err)
				expectedSnapshot = savedSnapshot
			}
			currentCtx := prompt.WithSnapshot(ctx, currentSnapshot)
			c := completionFor(o)
			c.Result.Status = "running"
			c.Result.ExitCode = nil
			elapsed := 4321
			c.Result.BackgroundedAfterMS = &elapsed
			if !bound {
				if err := s.CommitProcessModelReply(currentCtx, c); !errors.Is(err, recorderr.ErrConflict) {
					t.Fatalf("unbound work accepted: %v", err)
				}
				return
			}
			sqltest.Require(t, s.CommitProcessModelReply(currentCtx, c))
			want, err := processrun.ModelExecReply(prompt.WithSnapshot(ctx, expectedSnapshot), c.Result)
			sqltest.Require(t, err)
			got, found, err := s.ProcessModelReply(currentCtx, w, call)
			sqltest.Require(t, err)
			if !found || got != want {
				t.Fatalf("current configuration changed saved projection: %s want %s", got, want)
			}
			// A later caller with no snapshot must recover the same durable bytes.
			got, found, err = s.ProcessModelReply(ctx, w, call)
			sqltest.Require(t, err)
			if !found || got != want {
				t.Fatalf("snapshot lost during recovery: %s", got)
			}
			sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
			got, found, err = s.ProcessModelReply(currentCtx, w, call)
			sqltest.Require(t, err)
			if !found || got != want {
				t.Fatal("retry changed receipt")
			}
		})
	}
}
