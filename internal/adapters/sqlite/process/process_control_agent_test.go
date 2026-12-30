package process_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	processrun "github.com/dearsprout/sprout/internal/features/process"
)

func TestProcessControlAgentRecovery(t *testing.T) {
	for _, committed := range []bool{true, false} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			h := newControlHost()
			coordinator, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			w, o, call := controlFixture(t, s, "process.write")
			h.seed(o, "running")
			want := ""
			if committed {
				want, e = coordinator.ControlModel(ctx, w, call)
				sqltest.Require(t, e)
			}
			// Close the originating exec obligation independently of this interrupted
			// control call so the recovered model can finish its turn.
			sqltest.Require(t, s.SettleProcessInline(ctx, completionFor(o)))
			sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				var body struct {
					Messages []struct {
						Role   string `json:"role"`
						CallID string `json:"tool_call_id"`
						Text   string `json:"content"`
					} `json:"messages"`
				}
				if e := sqltest.DecodeModelFixture(req.Body, &body); e != nil {
					t.Error(e)
					rw.WriteHeader(500)
					return
				}
				found := 0
				for _, m := range body.Messages {
					if m.Role == "tool" && m.CallID == call.ID {
						found++
						if committed && m.Text != want {
							t.Error("changed exact tool reply")
						}
						if !committed && !strings.Contains(m.Text, "previous execution was interrupted") {
							t.Error("missing receipt became success", m.Text)
						}
					}
				}
				if found != 1 {
					t.Error("recovery count", found)
				}
				rw.Header().Set("Content-Type", "application/json")
				fmt.Fprint(rw, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"control recovery done"}}]}`)
			}))
			defer provider.Close()
			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: provider.URL, Model: "local-control-qa"}, nil, nil, nil, nil)
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); _ = runtime.Run(runCtx) }()
			defer func() { cancel(); <-done }()
			deadline := time.Now().Add(8 * time.Second)
			for {
				current, e := s.WorkByID(ctx, w.SessionID, w.ID)
				sqltest.Require(t, e)
				if current.State == "completed" {
					if current.Result != "control recovery done" {
						t.Fatal(current.Result)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("recovery did not finish: %s %s", current.State, current.Error)
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			<-done
			if calls.Load() != 1 {
				t.Fatal("model repeated", calls.Load())
			}
			wantWrites := 0
			if committed {
				wantWrites = 1
			}
			if h.counts["write"] != wantWrites {
				t.Fatal("recovery dispatched control again")
			}
		})
	}
}
