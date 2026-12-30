package work_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestQuotaAfterRestartReleasesChatQueue(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	submit := func(text string) workdata.Work {
		w, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Kind: "chat", Model: "fixture", Text: text})
		sqltest.Require(t, err)
		return w
	}
	first, next := submit("first"), submit("next")
	w, err := s.Claim(ctx, "previous", time.Minute)
	sqltest.Require(t, err)
	sqltest.PinPrompts(t, s, w)
	// The timer ran before the retry reservation. Only attempt 1 is durable.
	input := agent.Text("user", first.Text)
	input.ID, input.Seq = "input", 1
	cp := agent.Checkpoint{Version: 1, Model: w.Model, ItemSeq: 1, Attempts: 1,
		StartedAt: time.Now().Add(-time.Hour), Inference: agent.InferenceState{Attempt: 1, Active: true}}
	sqltest.Require(t, s.Commit(ctx, job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, w.ID, []agent.Item{input}, cp))
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=utc_now() WHERE work_id=?", w.ID)
	sqltest.Require(t, err)
	s.Close()

	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if calls.Add(1) == 1 {
			out.Header().Set("Retry-After", "7200")
			out.WriteHeader(429)
			fmt.Fprint(out, `{"error":{"code":"insufficient_quota","message":"Your quota is exhausted. PRIVATE"}}`)
			return
		}
		fmt.Fprint(out, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer server.Close()
	rt := sqltest.NewRuntime(reopened, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- rt.Run(runCtx) }()
	defer func() { cancel(); sqltest.Require(t, <-done) }()
	for runCtx.Err() == nil {
		next, err = reopened.WorkByID(ctx, room.ID, next.ID)
		sqltest.Require(t, err)
		if next.State == "completed" || next.State == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	first, err = reopened.WorkByID(ctx, room.ID, first.ID)
	sqltest.Require(t, err)
	if first.State != "failed" || first.Error != "quota_exhausted" || first.Generation != w.Generation+1 ||
		first.Resume == nil || first.Resume.Cursor.Attempts != 2 || first.Resume.Cursor.Inference.Retries != 0 ||
		next.State != "completed" || next.Result != "done" || calls.Load() != 2 {
		t.Fatalf("first=%s/%s generation=%d next=%s/%s calls=%d", first.State, first.Error, first.Generation, next.State, next.Error, calls.Load())
	}
	messages, err := reopened.Messages(ctx, room.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 4 || messages[2].Role != "assistant" || messages[2].Text != "这次没能完成回复，请稍后重试。" || messages[3].Text != "done" {
		t.Fatalf("unexpected conversation: %+v", messages)
	}
}
